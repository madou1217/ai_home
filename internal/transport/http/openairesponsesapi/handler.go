// Package openairesponsesapi 提供 OpenAI Responses 的 Go HTTP 入站适配器。
package openairesponsesapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/adapters/clientprotocol"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

const (
	// Path 是 OpenAI Responses create 的规范 HTTP 路径。
	Path = "/v1/responses"
	// DefaultMaxBodyBytes 与其它推理入口共用同一正文上限；常规图片和文档请求在其之内。
	DefaultMaxBodyBytes int64 = inferenceapi.MaxRequestBodyBytes
	// MaxBodyBytesLimit 防止 Composition Root 意外关闭请求体边界。
	MaxBodyBytesLimit int64 = 256 * 1024 * 1024
)

var (
	// ErrInvalidDependencies 表示 Handler 缺少协议、执行器或鉴权策略。
	ErrInvalidDependencies = errors.New("OpenAI Responses HTTP Handler 依赖无效")
	// ErrStreamingUnsupported 表示 ResponseWriter 不能即时刷新 SSE。
	ErrStreamingUnsupported = inferenceapi.ErrStreamingUnsupported
)

// Authorizer 是 Responses 请求使用的 Bearer 鉴权策略。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies 集中声明 Responses HTTP 入站适配器依赖。
type Dependencies struct {
	// Protocols 提供精确的 OpenAI Responses Decoder 和 Renderer。
	Protocols *clientprotocol.Registry
	// Executor 执行与客户端协议解耦的 Canonical 请求。
	Executor inferencegateway.Executor
	// Authorizer 在读取请求体前校验客户端凭据。
	Authorizer Authorizer
	// MaxBodyBytes 是单请求允许读取的最大字节数。
	MaxBodyBytes int64
	// DecodeErrorObserver 接收不含字段值的 Decoder 诊断；为空时不记录。
	DecodeErrorObserver func(error)
}

// Handler 负责鉴权、请求解码、Canonical 执行和 Responses 输出渲染。
type Handler struct {
	adapter             clientprotocol.Adapter
	executor            inferencegateway.Executor
	authorizer          Authorizer
	maxBodyBytes        int64
	decodeErrorObserver func(error)
}

// NewHandler 解析一次协议注册并创建默认失败关闭的 Responses Handler。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Executor == nil || dependencies.Authorizer == nil {
		return nil, ErrInvalidDependencies
	}
	maxBodyBytes := dependencies.MaxBodyBytes
	if maxBodyBytes == 0 {
		maxBodyBytes = DefaultMaxBodyBytes
	}
	if maxBodyBytes < 1 || maxBodyBytes > MaxBodyBytesLimit {
		return nil, ErrInvalidDependencies
	}
	adapter, err := dependencies.Protocols.Resolve(
		inference.ClientProtocolOpenAIResponses,
	)
	if err != nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		adapter:             adapter,
		executor:            dependencies.Executor,
		authorizer:          dependencies.Authorizer,
		maxBodyBytes:        maxBodyBytes,
		decodeErrorObserver: dependencies.DecodeErrorObserver,
	}, nil
}

// ServeHTTP 按鉴权、路由、方法、媒体类型和请求体的顺序失败关闭。
func (handler *Handler) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	if handler == nil ||
		handler.authorizer == nil ||
		!handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeAPIError(
			response,
			http.StatusUnauthorized,
			"authentication_error",
			"invalid_api_key",
			"Invalid API key",
		)
		return
	}
	if request.URL.Path != Path {
		writeAPIError(
			response,
			http.StatusNotFound,
			"invalid_request_error",
			"not_found",
			"Resource not found",
		)
		return
	}
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeAPIError(
			response,
			http.StatusMethodNotAllowed,
			"invalid_request_error",
			"method_not_allowed",
			"Method not allowed",
		)
		return
	}
	if request.URL.RawQuery != "" {
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_request_error",
			"invalid_query",
			"Query parameters are not supported",
		)
		return
	}
	var timing *requestTiming
	if request.Header.Get("X-Aih-Timing") == "1" {
		timing = newRequestTiming("", false)
		response = &timingWriter{ResponseWriter: response, timing: timing}
		defer func() {
			timing.log(response.Header().Get("X-Aih-Server-Account-Ref"))
		}()
	}

	ctx, err := inferenceapi.ContextWithPinnedAccount(request)
	if err != nil {
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_request_error",
			"invalid_account_ref",
			"Invalid account reference",
		)
		return
	}
	ctx = inferenceapi.ContextWithServedAccountHeaders(ctx, response)
	request = request.WithContext(ctx)

	body, err := inferenceapi.ReadJSONBody(
		response,
		request,
		handler.maxBodyBytes,
	)
	if err != nil {
		writeRequestError(response, err)
		return
	}
	ctx = inferenceapi.ContextWithRequestSessionKey(ctx, request.Header, body)
	request = request.WithContext(ctx)
	exchange, err := handler.adapter.Bind(body)
	if err != nil {
		if handler.decodeErrorObserver != nil {
			handler.decodeErrorObserver(err)
		}
		inferenceapi.MarkDecodeRejected(response)
		writeDecodeError(response, err)
		return
	}
	canonicalRequest := exchange.CanonicalRequest()
	if hint := inferenceapi.ProviderHint(request); hint != "" {
		canonicalRequest = canonicalRequest.WithProviderHint(hint)
	}
	canonicalRequest = inferenceapi.ApplyModelNamespace(request.Header.Get(inferenceapi.ModelNamespaceHeader), canonicalRequest)
	canonicalRequest = inferenceapi.ApplySessionModelAlias(request.Header.Get("X-Aih-Model-Alias"), canonicalRequest)
	if timing != nil {
		timing.markModel(canonicalRequest.Model(), canonicalRequest.Stream())
	}
	if canonicalRequest.Stream() {
		handler.executeStream(
			response,
			request,
			canonicalRequest,
			exchange.NewStreamRenderer(),
			timing,
		)
		return
	}
	handler.executeNonStream(
		response,
		request,
		canonicalRequest,
		exchange.NewResponseAggregator(),
		timing,
	)
}

// executeNonStream 聚合完整 Canonical 事件流后一次写入 JSON。
func (handler *Handler) executeNonStream(
	response http.ResponseWriter,
	request *http.Request,
	canonicalRequest inference.Request,
	aggregator clientprotocol.ResponseAggregator,
	timing *requestTiming,
) {
	sink := inferenceapi.NewNonStreamSink(aggregator)
	timing.markExecutorStart()
	executionErr := handler.executor.Execute(
		request.Context(),
		canonicalRequest,
		sink.Accept,
	)
	timing.markExecutorDone()
	failure, failed := sink.Failure()
	switch {
	case sink.Err() != nil:
		writeAPIError(
			response,
			http.StatusBadGateway,
			"server_error",
			"invalid_upstream_response",
			"Invalid upstream response",
		)
	case executionErr != nil:
		writeExecutionError(response, request.Context(), executionErr)
	case failed:
		writeCanonicalFailure(response, failure)
	default:
		data, err := aggregator.Marshal()
		if err != nil {
			writeAPIError(
				response,
				http.StatusBadGateway,
				"server_error",
				"incomplete_upstream_response",
				"Upstream response ended unexpectedly",
			)
			return
		}
		writeJSON(response, http.StatusOK, data)
	}
}

// executeStream 按 Renderer 事件即时写出 SSE，并保持调用方背压。
func (handler *Handler) executeStream(
	response http.ResponseWriter,
	request *http.Request,
	canonicalRequest inference.Request,
	renderer clientprotocol.StreamRenderer,
	timing *requestTiming,
) {
	stream, err := inferenceapi.NewSSEStream(response)
	if err != nil {
		writeAPIError(
			response,
			http.StatusInternalServerError,
			"server_error",
			"streaming_unavailable",
			"Streaming is unavailable",
		)
		return
	}
	execution := newResponseStream(response, stream, renderer, timing)
	timing.markExecutorStart()
	executionErr := handler.executor.Execute(
		request.Context(),
		canonicalRequest,
		execution.Accept,
	)
	timing.markExecutorDone()
	if execution.WriteFailed() {
		return
	}
	if failure, found := execution.PreCommitFailure(); found {
		writeCanonicalFailure(response, failure)
		return
	}
	if execution.Terminal() {
		return
	}
	if errors.Is(request.Context().Err(), context.Canceled) {
		return
	}
	switch {
	case execution.RenderFailed():
		execution.Finish(streamFailure{
			status:  http.StatusBadGateway,
			code:    "invalid_upstream_response",
			message: "Invalid upstream response",
		})
	case executionErr != nil:
		// 协议无法表达请求是客户端错误，不能报成 503 让客户端反复重试同一请求体。
		if inferenceapi.IsRequestNotRepresentable(executionErr) {
			if !execution.stream.Committed() {
				writeExecutionError(response, request.Context(), executionErr)
				return
			}
			execution.Finish(streamFailure{status: http.StatusBadRequest, code: "unsupported_parameter", message: "Request contains a parameter the upstream protocol does not support"})
			return
		}
		if inferenceapi.IsUnsupportedRouteCapabilities(executionErr) {
			if !execution.stream.Committed() {
				writeExecutionError(response, request.Context(), executionErr)
				return
			}
			execution.Finish(streamFailure{status: http.StatusBadRequest, code: "unsupported_capabilities", message: "The selected model route does not support the requested capabilities"})
			return
		}
		if rejection, ok := inferenceapi.PluginRejectionOf(executionErr); ok {
			execution.Finish(streamFailure{status: rejection.Status, code: rejection.Code, message: rejection.Message})
			return
		}
		if inferenceapi.IsRouteNotFound(executionErr) {
			execution.Finish(streamFailure{status: http.StatusNotFound, code: "model_not_found", message: "The requested model is not available"})
			return
		}
		if errors.Is(executionErr, inferencegateway.ErrAccountEgressUnavailable) {
			execution.Finish(streamFailure{
				status:  http.StatusServiceUnavailable,
				code:    "account_egress_unavailable",
				message: "The account network route is unavailable",
			})
			return
		}
		if inferenceapi.ApplyAdmissionRetryAfter(response.Header(), executionErr) {
			if !execution.stream.Committed() {
				writeExecutionError(response, request.Context(), executionErr)
				return
			}
			execution.Finish(streamFailure{
				status:  http.StatusTooManyRequests,
				code:    "account_temporarily_unavailable",
				message: "Inference capacity is temporarily unavailable, retry later",
			})
			return
		}
		execution.Finish(streamFailure{
			status:  http.StatusServiceUnavailable,
			code:    "upstream_unavailable",
			message: "Inference service is unavailable",
		})
	default:
		execution.Finish(streamDisconnectedFailure(requestid.FromContext(request.Context())))
	}
}

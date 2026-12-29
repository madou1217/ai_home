// Package anthropicmessagesapi 提供 Anthropic Messages 的 HTTP 入站适配器。
package anthropicmessagesapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/adapters/clientprotocol"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

const (
	// Path 是 Anthropic Messages create 的规范 HTTP 路径。
	Path = "/v1/messages"
	// DefaultMaxBodyBytes 与其它推理入口共用同一正文上限；常规图片和文档请求在其之内。
	DefaultMaxBodyBytes int64 = inferenceapi.MaxRequestBodyBytes
	// MaxBodyBytesLimit 防止 Composition Root 意外关闭请求体边界。
	MaxBodyBytesLimit int64 = 256 * 1024 * 1024
	// claudeCodeBetaQuery 是当前官方 Claude Code/SDK 的 Messages 查询合同。
	claudeCodeBetaQuery = "beta=true"
)

var (
	// ErrInvalidDependencies 表示 Handler 缺少协议、执行器或鉴权策略。
	ErrInvalidDependencies = errors.New("Anthropic Messages HTTP Handler 依赖无效")
	// ErrStreamingUnsupported 表示 ResponseWriter 不能即时刷新 SSE。
	ErrStreamingUnsupported = inferenceapi.ErrStreamingUnsupported
)

// Authorizer 是 Messages 请求使用的 API Key 鉴权策略。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies 集中声明 Messages HTTP 入站适配器依赖。
type Dependencies struct {
	Protocols           *clientprotocol.Registry
	Executor            inferencegateway.Executor
	Authorizer          Authorizer
	DecodeErrorObserver func(error)
	MaxBodyBytes        int64
}

// Handler 负责鉴权、请求解码、Canonical 执行和 Messages 响应渲染。
type Handler struct {
	adapter             clientprotocol.Adapter
	executor            inferencegateway.Executor
	authorizer          Authorizer
	decodeErrorObserver func(error)
	maxBodyBytes        int64
}

// NewHandler 解析一次协议注册并创建默认失败关闭的 Messages Handler。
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
		inference.ClientProtocolAnthropicMessages,
	)
	if err != nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		adapter:             adapter,
		executor:            dependencies.Executor,
		authorizer:          dependencies.Authorizer,
		decodeErrorObserver: dependencies.DecodeErrorObserver,
		maxBodyBytes:        maxBodyBytes,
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
			"Invalid API key",
		)
		return
	}
	if request.URL.Path != Path {
		writeAPIError(
			response,
			http.StatusNotFound,
			"not_found_error",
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
			"Method not allowed",
		)
		return
	}
	if request.URL.ForceQuery ||
		request.URL.RawQuery != "" &&
			request.URL.RawQuery != claudeCodeBetaQuery {
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_request_error",
			"Query parameters are not supported",
		)
		return
	}
	ctx, err := inferenceapi.ContextWithPinnedAccount(request)
	if err != nil {
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_request_error",
			"Invalid account reference",
		)
		return
	}
	ctx = inferenceapi.ContextWithServedAccountHeaders(ctx, response)
	request = request.WithContext(ctx)

	body, err := readJSONBody(response, request, handler.maxBodyBytes)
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
	if canonicalRequest.Stream() {
		handler.executeStream(
			response,
			request,
			canonicalRequest,
			exchange.NewStreamRenderer(),
		)
		return
	}
	handler.executeNonStream(
		response,
		request,
		canonicalRequest,
		exchange.NewResponseAggregator(),
	)
}

// executeNonStream 聚合完整 Canonical 事件流后一次写入 JSON。
func (handler *Handler) executeNonStream(
	response http.ResponseWriter,
	request *http.Request,
	canonicalRequest inference.Request,
	aggregator clientprotocol.ResponseAggregator,
) {
	sink := inferenceapi.NewNonStreamSink(aggregator)
	executionErr := handler.executor.Execute(
		request.Context(),
		canonicalRequest,
		sink.Accept,
	)
	failure, failed := sink.Failure()
	switch {
	case sink.Err() != nil:
		// 聚合失败只对客户端暴露笼统 502；真实原因交给诊断观察者，
		// 否则 "Invalid upstream response" 无法定位是哪个 Canonical 事件不合法。
		if handler.decodeErrorObserver != nil {
			handler.decodeErrorObserver(fmt.Errorf("Messages 响应聚合失败: %w", sink.Err()))
		}
		writeAPIError(
			response,
			http.StatusBadGateway,
			"api_error",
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
				"api_error",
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
) {
	stream, err := newSSEStream(response)
	if err != nil {
		writeAPIError(
			response,
			http.StatusInternalServerError,
			"api_error",
			"Streaming is unavailable",
		)
		return
	}
	execution := newResponseStream(stream, renderer)
	executionErr := handler.executor.Execute(
		request.Context(),
		canonicalRequest,
		execution.Accept,
	)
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
	switch {
	case execution.RenderFailed():
		if handler.decodeErrorObserver != nil {
			handler.decodeErrorObserver(fmt.Errorf("Messages 流式渲染失败: %w", execution.RenderError()))
		}
		writeStreamFailure(
			stream,
			response,
			http.StatusBadGateway,
			"api_error",
			"Invalid upstream response",
		)
	case executionErr != nil:
		if errors.Is(request.Context().Err(), context.Canceled) {
			return
		}
		if rejection, ok := inferenceapi.PluginRejectionOf(executionErr); ok {
			writeStreamFailure(stream, response, rejection.Status, "api_error", rejection.Message)
			return
		}
		if inferenceapi.IsUnsupportedRouteCapabilities(executionErr) {
			writeStreamFailure(stream, response, http.StatusBadRequest, "invalid_request_error", "The selected model route does not support the requested capabilities")
			return
		}
		if inferenceapi.IsRouteNotFound(executionErr) {
			writeStreamFailure(stream, response, http.StatusNotFound, "not_found_error", "The requested model is not available")
			return
		}
		if errors.Is(executionErr, inferencegateway.ErrAccountEgressUnavailable) {
			writeStreamFailure(
				stream,
				response,
				http.StatusServiceUnavailable,
				"api_error",
				"The account network route is unavailable",
			)
			return
		}
		if inferenceapi.ApplyAdmissionRetryAfter(response.Header(), executionErr) {
			writeStreamFailure(
				stream,
				response,
				http.StatusTooManyRequests,
				"rate_limit_error",
				"account_temporarily_unavailable",
			)
			return
		}
		writeStreamFailure(
			stream,
			response,
			http.StatusServiceUnavailable,
			"api_error",
			"Inference service is unavailable",
		)
	default:
		writeStreamFailure(
			stream,
			response,
			http.StatusBadGateway,
			"api_error",
			"Upstream response ended unexpectedly",
		)
	}
}

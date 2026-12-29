// Package openaichatcompletionsapi 提供 OpenAI Chat Completions 的 Go HTTP 入站适配器。
package openaichatcompletionsapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/adapters/clientprotocol"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

const (
	// Path 是 OpenAI Chat Completions create 的规范 HTTP 路径。
	Path = "/v1/chat/completions"
	// ZhipuCompatPath 是智谱官方 SDK 默认 base_url（/api/paas/v4）下的
	// Chat Completions 路径。它只是路径别名：请求体、鉴权、模型路由和响应
	// 仍走标准 OpenAI Chat 合同，不引入 Provider 分支。
	ZhipuCompatPath = "/api/paas/v4/chat/completions"
	// ArkCompatPath 是火山方舟官方 SDK 默认 base_url（/api/v3）下的
	// Chat Completions 路径；方舟请求/响应本身就是 OpenAI Chat 合同。
	ArkCompatPath = "/api/v3/chat/completions"
	// DefaultMaxBodyBytes 与其它推理入口共用同一正文上限；常规图片请求在其之内。
	DefaultMaxBodyBytes int64 = inferenceapi.MaxRequestBodyBytes
	// MaxBodyBytesLimit 防止 Composition Root 意外关闭请求体边界。
	MaxBodyBytesLimit int64 = 256 * 1024 * 1024
)

var (
	// ErrInvalidDependencies 表示 Handler 缺少协议、执行器或鉴权策略。
	ErrInvalidDependencies = errors.New("OpenAI Chat Completions HTTP Handler 依赖无效")
	// ErrStreamingUnsupported 表示 ResponseWriter 不能即时刷新 SSE。
	ErrStreamingUnsupported = inferenceapi.ErrStreamingUnsupported
)

// Authorizer 是 Chat Completions 请求使用的 Bearer 鉴权策略。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies 集中声明 Chat Completions HTTP 入站适配器依赖。
type Dependencies struct {
	// Protocols 提供精确的 Chat Completions Decoder 和 Renderer。
	Protocols *clientprotocol.Registry
	// Executor 执行与客户端协议解耦的 Canonical 请求。
	Executor inferencegateway.Executor
	// Authorizer 在读取请求体前校验客户端凭据。
	Authorizer Authorizer
	// MaxBodyBytes 是单请求允许读取的最大字节数。
	MaxBodyBytes    int64
	ContinuityStore inferencegateway.ThinkingContinuityStore
}

// Handler 负责鉴权、请求解码、Canonical 执行和 Chat Completions 输出渲染。
type Handler struct {
	adapter      clientprotocol.Adapter
	executor     inferencegateway.Executor
	authorizer   Authorizer
	maxBodyBytes int64
	continuity   thinkingContinuity
}

// NewHandler 解析一次协议注册并创建默认失败关闭的 Chat Completions Handler。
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
		inference.ClientProtocolOpenAIChatCompletions,
	)
	if err != nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		adapter:      adapter,
		executor:     dependencies.Executor,
		authorizer:   dependencies.Authorizer,
		maxBodyBytes: maxBodyBytes,
		continuity:   thinkingContinuity{store: dependencies.ContinuityStore},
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
		writeDecodeError(response, err)
		return
	}
	canonicalRequest := exchange.CanonicalRequest()
	canonicalRequest, err = applyChatReasoningCompatibility(request.Header, canonicalRequest)
	if err != nil {
		writeAPIError(response, http.StatusBadRequest, "invalid_request_error", "conflicting_reasoning_option", "Invalid or conflicting Chat reasoning compatibility option")
		return
	}
	if hint := inferenceapi.ProviderHint(request); hint != "" {
		canonicalRequest = canonicalRequest.WithProviderHint(hint)
	}
	canonicalRequest = inferenceapi.ApplyModelNamespace(request.Header.Get(inferenceapi.ModelNamespaceHeader), canonicalRequest)
	canonicalRequest = inferenceapi.ApplySessionModelAlias(request.Header.Get("X-Aih-Model-Alias"), canonicalRequest)
	// Keep the pre-continuity request: a degraded continuity turn must run the
	// original stateless request, not a partially restored one.
	originalRequest := canonicalRequest
	preparedCtx, preparedRequest, prepErr := handler.continuity.prepare(request.Context(), request.Header, canonicalRequest)
	switch {
	case prepErr == nil:
		canonicalRequest = preparedRequest
		request = request.WithContext(preparedCtx)
	case errors.Is(prepErr, errContinuityDegraded):
		// Expired/evicted/conflicting state or a missing store must not fail an
		// otherwise serviceable conversation; run stateless and say so.
		log.Printf("thinking continuity: degraded to stateless: %v", prepErr)
		response.Header().Set("X-Aih-Thinking-Continuity", "degraded")
		canonicalRequest = originalRequest
	default:
		writeAPIError(response, http.StatusBadRequest, "invalid_request_error", "thinking_continuity_unavailable", "Thinking continuity requires an exact session, pinned account and matching history")
		return
	}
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
		captureContinuity(request.Context(), sink.Accept),
	)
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
		writeExecutionError(response, request.Context(), executionErr, "inference_unavailable")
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
		if err := commitContinuity(request.Context(), response.Header()); err != nil {
			// The upstream response is already complete; a continuity-store
			// failure must not turn a successful turn into a failed one.
			log.Printf("thinking continuity: commit failed, delivering response without continuity: %v", err)
			response.Header().Set("X-Aih-Thinking-Continuity", "degraded")
		}
		writeJSON(response, http.StatusOK, data)
	}
}

// executeStream 按 Renderer 事件即时写出 data-only SSE，并保持调用方背压。
func (handler *Handler) executeStream(
	response http.ResponseWriter,
	request *http.Request,
	canonicalRequest inference.Request,
	renderer clientprotocol.StreamRenderer,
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
	execution := newResponseStream(response, stream, renderer)
	if c := captureFromContext(request.Context()); c != nil {
		// Commit before the terminal SSE frame ([DONE]) is flushed to the client,
		// using a detached bounded context so a client closing the socket or
		// sending the next turn immediately upon [DONE] never cancels or races
		// the durable continuity write.
		c.finalize = func() {
			commitCtx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 5*time.Second)
			defer cancel()
			if err := commitContinuity(commitCtx, response.Header()); err != nil {
				log.Printf("thinking continuity: commit failed, stream continues degraded: %v", err)
				response.Header().Set("X-Aih-Thinking-Continuity", "degraded")
			}
		}
	}
	executionErr := handler.executor.Execute(
		request.Context(),
		canonicalRequest,
		captureContinuity(request.Context(), execution.Accept),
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
		// Before the first SSE frame use the same status, scope and Retry-After
		// mapping as a non-streaming request, including admission rejections.
		if !execution.stream.Committed() {
			writeExecutionError(response, request.Context(), executionErr, "upstream_unavailable")
			return
		}
		if inferenceapi.IsRequestNotRepresentable(executionErr) {
			execution.Finish(streamFailure{status: http.StatusBadRequest, code: "unsupported_parameter", message: "Request contains a parameter the upstream protocol does not support", nonRetryable: true})
			return
		}
		if inferenceapi.IsUnsupportedRouteCapabilities(executionErr) {
			execution.Finish(streamFailure{status: http.StatusBadRequest, code: "unsupported_capabilities", message: "The selected model route does not support the requested capabilities", nonRetryable: true})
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
		execution.Finish(streamFailure{
			status:  http.StatusServiceUnavailable,
			code:    "upstream_unavailable",
			message: "Inference service is unavailable",
		})
	default:
		execution.Finish(streamFailure{
			status:  http.StatusBadGateway,
			code:    "stream_disconnected",
			message: "Upstream response ended unexpectedly",
		})
	}
}

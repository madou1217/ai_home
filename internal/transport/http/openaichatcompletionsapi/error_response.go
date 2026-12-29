package openaichatcompletionsapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/madou1217/ai_home/application/inferencegateway"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/adapters/clientprotocol/openaichatcompletions"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

// apiErrorResponse 是 OpenAI API 错误的稳定外层结构。
type apiErrorResponse struct {
	Error apiErrorView `json:"error"`
}

// apiErrorView 只暴露低敏错误类别、稳定代码和安全消息。
type apiErrorView struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

// writeRequestError 映射 HTTP 请求体边界错误。
func writeRequestError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, inferenceapi.ErrRequestTooLarge):
		writeAPIError(
			response,
			http.StatusRequestEntityTooLarge,
			"request_too_large",
			"request_too_large",
			"Request body is too large",
		)
	case inferenceapi.IsUnsupportedRequestBodyShape(err):
		inferenceapi.MarkDecodeRejected(response)
		writeAPIError(
			response,
			http.StatusUnsupportedMediaType,
			"invalid_request_error",
			"unsupported_media_type",
			"Content type is not supported",
		)
	default:
		writeAPIError(
			response,
			http.StatusBadRequest,
			"invalid_request_error",
			"invalid_request_body",
			"Invalid request body",
		)
	}
}

// writeDecodeError 映射 Adapter 的安全错误类别，不回显字段值。
func writeDecodeError(response http.ResponseWriter, err error) {
	// 解码拒绝在客户端只看到稳定文案；把低敏的类别与字段路径记进服务端日志，
	// 否则「Invalid request」只能靠猜（客户端历史形状无法本地复现时尤其如此）。
	log.Printf("openai chat decode rejected: %v", err)
	var decoded *openaichatcompletions.DecodeError
	var param *string
	if errors.As(err, &decoded) {
		field := decoded.Field()
		if field != "" {
			param = &field
		}
	}
	switch {
	case errors.Is(err, openaichatcompletions.ErrUnsupportedFeature):
		inferenceapi.MarkDecodeRejected(response)
		writeAPIErrorParam(response, http.StatusBadRequest, "invalid_request_error", "unsupported_feature", "Request feature is not supported", param)
	case errors.Is(err, openaichatcompletions.ErrInvalidChatCompletionsRequest):
		inferenceapi.MarkDecodeRejected(response)
		writeAPIErrorParam(response, http.StatusBadRequest, "invalid_request_error", "invalid_request", "Invalid request", param)
	default:
		writeAPIError(response, http.StatusInternalServerError, "server_error", "invalid_protocol_adapter", "Request decoder is unavailable")
	}
}

// writeExecutionError 在请求仍可写时返回稳定的服务不可用错误。
func writeExecutionError(response http.ResponseWriter, ctx context.Context, err error, fallbackCode string) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	// gateway.attempt 的拒绝是请求级裁决：按插件给的状态码与稳定码写出，不压成 503。
	if rejection, ok := inferenceapi.PluginRejectionOf(err); ok {
		writeAPIError(response, rejection.Status, "server_error", rejection.Code, rejection.Message)
		return
	}
	if inferenceapi.IsRequestNotRepresentable(err) {
		writeAPIError(response, http.StatusBadRequest, "invalid_request_error", "unsupported_parameter", "Request contains a parameter the upstream protocol does not support")
		return
	}
	if inferenceapi.IsUnsupportedRouteCapabilities(err) {
		writeAPIError(response, http.StatusBadRequest, "invalid_request_error", "unsupported_capabilities", "The selected model route does not support the requested capabilities")
		return
	}
	if rejection, ok := inferenceapi.ClientKeyScopeRejectionOf(err); ok {
		writeAPIError(response, rejection.Status, "invalid_request_error", rejection.Code, rejection.Message)
		return
	}
	if inferenceapi.IsRouteNotFound(err) {
		writeAPIError(response, http.StatusNotFound, "invalid_request_error", "model_not_found", "The requested model is not available")
		return
	}
	if errors.Is(err, inferencegateway.ErrNoRoutableAccount) {
		writeAPIError(response, http.StatusServiceUnavailable, "server_error", "no_routable_account", "No account is currently available for this model")
		return
	}
	if errors.Is(err, inferencegateway.ErrAccountEgressUnavailable) {
		writeAPIError(response, http.StatusServiceUnavailable, "server_error", "account_egress_unavailable", "The account network route is unavailable")
		return
	}
	if inferenceapi.ApplyAdmissionRetryAfter(response.Header(), err) {
		writeAPIError(
			response,
			http.StatusTooManyRequests,
			"rate_limit_error",
			"account_temporarily_unavailable",
			"Inference capacity is temporarily unavailable, retry later",
		)
		return
	}
	writeAPIError(
		response,
		http.StatusServiceUnavailable,
		"server_error",
		fallbackCode,
		"Inference service is unavailable",
	)
}

// writeCanonicalFailure 保留 Canonical 安全错误类别和消息。
func writeCanonicalFailure(
	response http.ResponseWriter,
	failure inference.ResponseFailure,
) {
	if !failure.IsValid() {
		writeAPIError(
			response,
			http.StatusBadGateway,
			"server_error",
			"invalid_upstream_failure",
			"Invalid upstream failure",
		)
		return
	}
	writeAPIError(
		response,
		failureHTTPStatus(failure),
		failureErrorType(failure),
		failure.Code(),
		failure.SafeMessage(),
	)
}

// failureErrorType 把内部稳定代码映射为 OpenAI 公开错误类别。
func failureErrorType(failure inference.ResponseFailure) string {
	switch failureHTTPStatus(failure) {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	default:
		return "server_error"
	}
}

// failureHTTPStatus 将 Canonical 失败类别映射为 OpenAI HTTP 状态。
func failureHTTPStatus(failure inference.ResponseFailure) int {
	switch failure.Code() {
	case "invalid_request_error",
		string(runtimecore.FailureInvalidRequest),
		string(runtimecore.FailureModelUnsupported):
		return http.StatusBadRequest
	case "authentication_error",
		string(runtimecore.FailureCredentialRejected),
		string(runtimecore.FailureReauthenticationRequired):
		return http.StatusUnauthorized
	case "permission_error",
		string(runtimecore.FailureBillingBlocked),
		string(runtimecore.FailureWorkspaceDeactivated),
		string(runtimecore.FailureRegionUnsupported),
		string(runtimecore.FailureSafetyRejected):
		return http.StatusForbidden
	case "not_found_error",
		string(runtimecore.FailureNotFound):
		return http.StatusNotFound
	case "request_too_large":
		return http.StatusRequestEntityTooLarge
	case "rate_limit_error",
		string(runtimecore.FailureRateLimited),
		string(runtimecore.FailureQuotaExhausted):
		return http.StatusTooManyRequests
	case string(runtimecore.FailureRequestTimeout):
		return http.StatusGatewayTimeout
	case string(runtimecore.FailureModelOverloaded),
		string(runtimecore.FailureUpstreamUnavailable),
		string(runtimecore.FailurePoolExhausted):
		return http.StatusServiceUnavailable
	case string(runtimecore.FailureUpstreamEdgeRejected):
		// 站点边缘拒绝（WAF 拦截页 / 网关请求格式拒绝）与账号无关：
		// 交付 502 而不是让客户端把上游 401/403 当成账号问题（与 Node 同语义）。
		return http.StatusBadGateway
	default:
		return http.StatusBadGateway
	}
}

// writeAPIError 写入禁止缓存的 OpenAI JSON 错误。
func writeAPIError(
	response http.ResponseWriter,
	status int,
	errorType string,
	code string,
	message string,
) {
	writeAPIErrorParam(response, status, errorType, code, message, nil)
}

func writeAPIErrorParam(response http.ResponseWriter, status int, errorType, code, message string, param *string) {
	data, err := json.Marshal(apiErrorResponse{
		Error: apiErrorView{
			Message: message,
			Type:    errorType,
			Param:   param,
			Code:    code,
		},
	})
	if err != nil {
		http.Error(response, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(response, status, data)
}

// writeJSON 写入禁止 MIME 猜测和缓存的完整 JSON。
func writeJSON(response http.ResponseWriter, status int, data []byte) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.WriteHeader(status)
	_, _ = response.Write(data)
}

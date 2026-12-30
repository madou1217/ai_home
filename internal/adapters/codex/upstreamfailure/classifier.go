// Package upstreamfailure 把 Codex 结构化上游错误映射为统一运行态分类。
package upstreamfailure

import (
	"time"

	failurecontract "github.com/madou1217/ai_home/contracts/upstream-failure"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/failureprovenance"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
)

// Input 是 Codex HTTP 或 SSE observer 提交的低敏错误投影。
type Input struct {
	// StatusCode 是 Codex HTTP 状态；流内错误允许使用 200。
	StatusCode int
	// ErrorType 是 observer 提取的稳定错误类型标识。
	ErrorType string
	// ErrorCode 是 observer 提取的稳定错误代码标识。
	ErrorCode string
	// RetryAfter 是 Codex 给出的有限恢复等待提示。
	RetryAfter time.Duration
}

// Classify 按确定的 Codex 信号优先级返回单一失败分类。
func Classify(input Input) (sharedfailure.Classification, error) {
	response, err := sharedfailure.NormalizeResponseInput(
		sharedfailure.ResponseInput{
			StatusCode: input.StatusCode,
			ErrorType:  input.ErrorType,
			ErrorCode:  input.ErrorCode,
			RetryAfter: input.RetryAfter,
		},
	)
	if err != nil {
		return sharedfailure.Classification{}, err
	}

	if match, matched := failurecontract.Resolve(sharedfailure.SignalInputFrom(
		"codex",
		input.StatusCode,
		input.ErrorType,
		input.ErrorCode,
		input.RetryAfter,
		nil,
	)); matched {
		kind := runtimecore.FailureKind(match.Semantic)
		classification, classifyErr := sharedfailure.ClassifySignal(
			match,
			input.StatusCode,
			sharedfailure.SignalRetryAfter(kind, input.StatusCode, response.RetryAfter()),
		)
		return classification, classifyErr
	}

	kind, carriesRetryAfter := classifyResponse(response)
	retryAfter := time.Duration(0)
	if carriesRetryAfter {
		retryAfter = response.RetryAfter()
		if retryAfter == 0 {
			retryAfter = defaultRetryAfter(response, kind)
		}
		if retryAfter > runtimecore.MaxCooldownHint {
			retryAfter = 0
		}
	}
	var classification sharedfailure.Classification
	switch kind {
	case runtimecore.FailureQuotaExhausted:
		classification, err = sharedfailure.NewBlockingClassification(kind, codexQuotaScope(response))
	case runtimecore.FailurePermissionDenied:
		classification, err = sharedfailure.NewBlockingClassification(kind, runtimecore.BlockScopeAccountModel)
	case runtimecore.FailureRegionUnsupported:
		classification, err = sharedfailure.NewBlockingClassification(kind, runtimecore.BlockScopeAccount)
	default:
		classification, err = sharedfailure.NewClassification(kind, retryAfter)
	}
	if err != nil {
		return classification, err
	}
	// 没有命中契约也要区分有结构的响应与连接失败。仅使用已经规范化的标识。
	return classification.WithProvenance(failureprovenance.New(
		failureprovenance.SourceObserverStructural, "codex.response.fallback", "codex",
		response.ErrorType(), response.ErrorCode(), response.StatusCode(),
	)), nil
}

// defaultRetryAfter mirrors Node's status-specific cooldowns. The domain policy
// remains provider-neutral; HTTP status evidence supplies the concrete hint.
func defaultRetryAfter(response sharedfailure.Response, kind runtimecore.FailureKind) time.Duration {
	switch {
	case response.StatusCode() == 503 && kind == runtimecore.FailureUpstreamUnavailable:
		return runtimecore.ConfiguredGuessedCooldown()
	case response.StatusCode() >= 500 && kind == runtimecore.FailureUpstreamUnavailable:
		return runtimecore.ConfiguredGuessedCooldown()
	case response.StatusCode() == 529 && kind == runtimecore.FailureModelOverloaded:
		return runtimecore.ConfiguredGuessedCooldown()
	default:
		return 0
	}
}

// codexQuotaScope 区分明确账号额度与仅有当前模型长窗口的证据。
func codexQuotaScope(
	response sharedfailure.Response,
) runtimecore.BlockScope {
	if response.ErrorCode() == "insufficient_quota" || isUsageLimitReached(response) {
		return runtimecore.BlockScopeAccount
	}
	return runtimecore.BlockScopeAccountModel
}

// isUsageLimitReached 识别 ChatGPT 套餐额度用尽（5 小时 / 每周窗口）。
//
// 真实错误帧形如 {"type":"error","status":429,"error":{"type":"usage_limit_reached",
// "resets_at":...}}，不带 Retry-After 头；按普通 429 处理只会短暂冷却，冷却一过会话
// 又被派回这个已耗尽的账号。额度是整个账号的，按账号阻塞到用量快照显示恢复。
func isUsageLimitReached(response sharedfailure.Response) bool {
	return response.ErrorType() == "usage_limit_reached" ||
		response.ErrorCode() == "usage_limit_reached"
}

// classifyResponse 先处理明确业务代码，再使用 HTTP 状态作为保守兜底。
func classifyResponse(
	response sharedfailure.Response,
) (runtimecore.FailureKind, bool) {
	errorType := response.ErrorType()
	errorCode := response.ErrorCode()

	switch {
	case errorCode == "insufficient_quota", isUsageLimitReached(response):
		return runtimecore.FailureQuotaExhausted, false
	case errorCode == "billing_not_active":
		return runtimecore.FailureBillingBlocked, false
	case errorCode == "invalid_api_key":
		return runtimecore.FailureCredentialRejected, false
	case response.StatusCode() == 402 && errorCode == "deactivated_workspace":
		return runtimecore.FailureWorkspaceDeactivated, false
	case errorCode == "model_at_capacity":
		return runtimecore.FailureModelOverloaded, true
	case errorCode == "model_not_found":
		return runtimecore.FailureModelUnsupported, false
	case errorCode == "content_policy_violation":
		return runtimecore.FailureSafetyRejected, false
	case isRateLimit(response.StatusCode(), errorType, errorCode) &&
		response.RetryAfter() > runtimecore.MaxCooldownHint:
		return runtimecore.FailureQuotaExhausted, false
	case isRateLimit(response.StatusCode(), errorType, errorCode):
		return runtimecore.FailureRateLimited, true
	case response.StatusCode() == 401:
		return runtimecore.FailureCredentialRejected, false
	case response.StatusCode() == 403:
		return runtimecore.FailureCredentialRejected, false
	case response.StatusCode() == 451:
		return runtimecore.FailureRegionUnsupported, false
	case response.StatusCode() == 529:
		return runtimecore.FailureModelOverloaded, true
	case response.StatusCode() == 408:
		return runtimecore.FailureUnclassified, false
	case response.StatusCode() >= 500 ||
		errorCode == "server_error" ||
		(response.StatusCode() == 200 && errorType == "server_error"):
		return runtimecore.FailureUpstreamUnavailable, true
	case response.StatusCode() == 400 ||
		response.StatusCode() == 422 ||
		errorType == "invalid_request_error":
		return runtimecore.FailureInvalidRequest, false
	case response.StatusCode() == 404:
		return runtimecore.FailureNotFound, false
	default:
		return runtimecore.FailureUnclassified, false
	}
}

// isRateLimit 判断响应是否包含普通速率限制的稳定证据。
func isRateLimit(statusCode int, errorType string, errorCode string) bool {
	return statusCode == 429 ||
		errorType == "rate_limit_error" ||
		errorCode == "rate_limit_exceeded"
}

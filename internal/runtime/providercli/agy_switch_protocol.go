package providercli

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/accounts/agy"
	agyfailure "github.com/madou1217/ai_home/internal/adapters/agy/upstreamfailure"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
)

const (
	agyCloudCodeURLEnv      = "CLOUD_CODE_URL"
	agyAutoSwitchMaxWait    = 60 * time.Second
	agyAutoSwitchMaxAttempt = 32
	agyProactiveRefreshLead = 2 * time.Minute
	agyProjectCacheTTL      = 30 * time.Minute
	agyEmptyProjectCacheTTL = 5 * time.Minute
	agyLoadProjectTimeout   = 15 * time.Second
	agyMaxProjectBytes      = 2 * 1024 * 1024
)

var agyControlPlaneSuffixes = []string{
	":loadCodeAssist",
	":fetchAvailableModels",
	":retrieveUserQuotaSummary",
	":fetchUserInfo",
	":fetchAdminControls",
	":listExperiments",
	":countTokens",
	":onboardUser",
}

func agyAutoSwitchProvider(providerID string) bool {
	return strings.EqualFold(strings.TrimSpace(providerID), agy.ProviderID)
}

// agyUpstreamOrigin resolves the Code Assist origin (without trailing /v1internal)
// so joining incoming /v1internal:* paths never duplicates the version prefix.
func agyUpstreamOrigin(environment []string) (*url.URL, error) {
	raw := ""
	if value, ok := environmentValue(environment, agyCloudCodeURLEnv); ok && strings.TrimSpace(value) != "" {
		raw = strings.TrimSpace(value)
	} else {
		raw = strings.TrimSpace(agy.EffectiveDefaultBaseURL())
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("agy 上游地址无效")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("agy 上游地址协议不受支持")
	}
	path := strings.TrimRight(parsed.Path, "/")
	if len(path) >= len("/v1internal") && strings.EqualFold(path[len(path)-len("/v1internal"):], "/v1internal") {
		path = strings.TrimRight(path[:len(path)-len("/v1internal")], "/")
	}
	return &url.URL{
		Scheme: scheme,
		Host:   parsed.Host,
		Path:   path,
	}, nil
}

func isAgyInferencePath(path string) bool {
	normalized := strings.TrimRight(strings.TrimSpace(path), "/")
	return strings.HasSuffix(normalized, ":streamGenerateContent") ||
		strings.HasSuffix(normalized, ":generateContent")
}

func isAgyControlPlanePath(path string) bool {
	normalized := strings.TrimRight(strings.TrimSpace(path), "/")
	for _, suffix := range agyControlPlaneSuffixes {
		if strings.HasSuffix(normalized, suffix) {
			return true
		}
	}
	return false
}

func isAgyLoadCodeAssistPath(path string) bool {
	return strings.HasSuffix(strings.TrimRight(strings.TrimSpace(path), "/"), ":loadCodeAssist")
}

func agyRequestModel(body []byte) string {
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

// rewriteAgyRequestProject replaces top-level "project" only when the request
// already carries that field, avoiding injecting it into endpoints like :loadCodeAssist.
func rewriteAgyRequestProject(body []byte, project string) []byte {
	trimmed := strings.TrimSpace(project)
	if trimmed == "" || len(body) == 0 {
		return body
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil || doc == nil {
		return body
	}
	rawExisting, exists := doc["project"]
	if !exists {
		return body
	}
	var existing string
	if json.Unmarshal(rawExisting, &existing) == nil && existing == trimmed {
		return body
	}
	encodedProject, err := json.Marshal(trimmed)
	if err != nil {
		return body
	}
	doc["project"] = json.RawMessage(encodedProject)
	rewritten, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return rewritten
}

type agyErrorEnvelope struct {
	code            string
	status          string
	message         string
	reason          string
	retryDelay      time.Duration
	quotaResetDelay time.Duration
	quotaResetAt    time.Time
}

func parseAgyErrorEnvelope(body []byte) agyErrorEnvelope {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return agyErrorEnvelope{}
	}
	type detailPayload struct {
		Reason     string            `json:"reason"`
		RetryDelay string            `json:"retryDelay"`
		Metadata   map[string]string `json:"metadata"`
	}
	type errorWrapper struct {
		Error struct {
			Code    json.RawMessage `json:"code"`
			Status  string          `json:"status"`
			Message string          `json:"message"`
			Details []detailPayload `json:"details"`
		} `json:"error"`
	}
	var wrapper errorWrapper
	if strings.HasPrefix(trimmed, "[") {
		var list []errorWrapper
		if json.Unmarshal(body, &list) != nil || len(list) == 0 {
			return agyErrorEnvelope{}
		}
		wrapper = list[0]
	} else if json.Unmarshal(body, &wrapper) != nil {
		return agyErrorEnvelope{}
	}

	env := agyErrorEnvelope{
		status:  strings.TrimSpace(wrapper.Error.Status),
		message: strings.TrimSpace(wrapper.Error.Message),
	}
	if len(wrapper.Error.Code) > 0 {
		var number json.Number
		if json.Unmarshal(wrapper.Error.Code, &number) == nil {
			env.code = number.String()
		} else {
			_ = json.Unmarshal(wrapper.Error.Code, &env.code)
			env.code = strings.TrimSpace(env.code)
		}
	}
	for _, detail := range wrapper.Error.Details {
		if env.reason == "" && strings.TrimSpace(detail.Reason) != "" {
			env.reason = strings.TrimSpace(detail.Reason)
		}
		if d := parsePositiveDuration(detail.RetryDelay); d > env.retryDelay {
			env.retryDelay = d
		}
		if detail.Metadata != nil {
			if d := parsePositiveDuration(detail.Metadata["quotaResetDelay"]); d > env.quotaResetDelay {
				env.quotaResetDelay = d
			}
			if ts := parseAgyResetTimestamp(detail.Metadata["quotaResetTimeStamp"]); ts.After(env.quotaResetAt) {
				env.quotaResetAt = ts
			}
		}
	}
	return env
}

func parsePositiveDuration(raw string) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

func parseAgyResetTimestamp(raw string) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t
	}
	return time.Time{}
}

type agyFailureDecision struct {
	kind        runtimecore.FailureKind
	action      autoSwitchFailureAction
	until       time.Time
	reason      string
	refreshable bool
}

func ceilToMillisecond(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	rem := d % time.Millisecond
	if rem == 0 {
		return d
	}
	return d - rem + time.Millisecond
}

func sanitizeAgyFailureToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 80 {
		return ""
	}
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':':
		default:
			return ""
		}
	}
	return trimmed
}

func classifyAgyHTTPFailure(
	statusCode int,
	header http.Header,
	body []byte,
	observedAt time.Time,
) (agyFailureDecision, bool) {
	if _, edgeRejected := sharedfailure.ObserveEdgeRejection(statusCode, header, body); edgeRejected {
		return agyFailureDecision{
			kind:   runtimecore.FailureUpstreamEdgeRejected,
			action: autoSwitchActionNone,
		}, true
	}
	env := parseAgyErrorEnvelope(body)
	retryAfter, _ := sharedfailure.ParseRetryAfter(strings.TrimSpace(header.Get("Retry-After")), observedAt)

	explicitUntil := env.quotaResetAt
	for _, duration := range []time.Duration{env.quotaResetDelay, env.retryDelay, retryAfter} {
		if duration > 0 {
			candidate := observedAt.Add(duration)
			if candidate.After(explicitUntil) {
				explicitUntil = candidate
			}
		}
	}

	classifierRetryAfter := retryAfter
	if explicitUntil.After(observedAt) {
		if explicitDuration := explicitUntil.Sub(observedAt); explicitDuration > classifierRetryAfter {
			classifierRetryAfter = explicitDuration
		}
	}
	classifierRetryAfter = ceilToMillisecond(classifierRetryAfter)
	if classifierRetryAfter > runtimecore.MaxCooldownHint {
		classifierRetryAfter = runtimecore.MaxCooldownHint.Truncate(time.Millisecond)
	}

	regionDenied := statusCode == http.StatusUnavailableForLegalReasons || isAgyRegionDeniedMessage(env.message)
	safeStatus := sanitizeAgyFailureToken(env.status)
	safeCode := sanitizeAgyFailureToken(env.code)
	classification, _, err := agyfailure.Classify(agyfailure.Input{
		StatusCode:   statusCode,
		Status:       safeStatus,
		Code:         safeCode,
		RegionDenied: regionDenied,
		RetryAfter:   classifierRetryAfter,
	})
	if err != nil {
		// Fall back to HTTP status only so unexpected RPC metadata never bypasses switching.
		classification, _, err = agyfailure.Classify(agyfailure.Input{
			StatusCode:   statusCode,
			RegionDenied: regionDenied,
			RetryAfter:   classifierRetryAfter,
		})
		if err != nil {
			return agyFailureDecision{}, false
		}
	}

	kind := classification.Kind()
	if statusCode == http.StatusRequestTimeout && kind == runtimecore.FailureUnclassified {
		kind = runtimecore.FailureRequestTimeout
	}

	decision := agyFailureDecision{
		kind:   kind,
		reason: env.reason,
		refreshable: statusCode == http.StatusUnauthorized ||
			strings.EqualFold(safeStatus, "unauthenticated") ||
			kind == runtimecore.FailureReauthenticationRequired,
	}
	switch kind {
	case runtimecore.FailureCredentialRejected,
		runtimecore.FailureStaticCredentialRejected,
		runtimecore.FailureReauthenticationRequired,
		runtimecore.FailureRegionUnsupported,
		runtimecore.FailureQuotaExhausted,
		runtimecore.FailureBillingBlocked,
		runtimecore.FailureWorkspaceDeactivated:
		decision.action = autoSwitchActionInvalidateAccount
	case runtimecore.FailureModelUnsupported:
		decision.action = autoSwitchActionBlockModel
	case runtimecore.FailureRateLimited:
		if isAgyAccountDisabledSignal(env) {
			decision.action = autoSwitchActionInvalidateAccount
			return decision, true
		}
		decision.action = autoSwitchActionRateLimit
		if explicitUntil.After(observedAt) {
			decision.until = explicitUntil
		} else {
			decision.until = observedAt.Add(runtimecore.GuessedCooldown)
		}
	case runtimecore.FailureModelOverloaded,
		runtimecore.FailureUpstreamUnavailable,
		runtimecore.FailureRequestTimeout:
		decision.action = autoSwitchActionTransientCooldown
		if explicitUntil.After(observedAt) {
			decision.until = explicitUntil
		} else {
			decision.until = observedAt.Add(runtimecore.GuessedCooldown)
		}
	default:
		decision.action = autoSwitchActionNone
	}
	return decision, true
}

func isAgyRegionDeniedMessage(message string) bool {
	normalized := strings.ToLower(strings.TrimSpace(message))
	if strings.Contains(normalized, "eligibility check failed") &&
		(strings.Contains(normalized, "not currently available in your location") ||
			strings.Contains(normalized, "not eligible for antigravity")) {
		return true
	}
	return strings.Contains(normalized, "not available in your country") ||
		strings.Contains(normalized, "not available in your region")
}

func isAgyAccountDisabledSignal(env agyErrorEnvelope) bool {
	if strings.EqualFold(env.reason, "ACCOUNT_DISABLED") {
		return true
	}
	normalized := strings.ToLower(env.message)
	return strings.Contains(normalized, "account has been disabled") ||
		strings.Contains(normalized, "account is disabled") ||
		strings.Contains(normalized, "account suspended") ||
		strings.Contains(normalized, "account has been suspended") ||
		strings.Contains(normalized, "violation of terms")
}

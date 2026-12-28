package agy

import "strings"

// AGY upstream quotas are grouped into two model pools (Gemini and Claude & GPT),
// each with two independent sliding windows (5h and Weekly).
const (
	QuotaPoolGemini         = "gemini"
	QuotaPoolClaudeGPT      = "claude_gpt"
	QuotaPoolGeminiTitle    = "Gemini 模型池"
	QuotaPoolClaudeGPTTitle = "Claude & GPT 模型池"

	QuotaWindow5hKey            = "5h"
	QuotaWindowWeekKey          = "week"
	QuotaWindow5hMinutes        = int64(300)
	QuotaWindowWeekMinutes      = int64(10080)
	QuotaWeeklyThresholdMinutes = int64(360)

	QuotaKeyGemini5h     = "rate_limit:gemini_5h"
	QuotaKeyGeminiWeek   = "rate_limit:gemini_week"
	QuotaKeyClaudeGPT5h  = "rate_limit:claude_gpt_5h"
	QuotaKeyClaudeGPTWeek = "rate_limit:claude_gpt_week"
)

// ResolveQuotaPool maps an AGY model ID or quota key to its model pool key and title.
func ResolveQuotaPool(modelOrKey string) (poolKey string, poolTitle string) {
	normalized := strings.ToLower(strings.TrimSpace(modelOrKey))
	normalized = strings.TrimPrefix(normalized, "rate_limit:")
	if normalized == QuotaPoolClaudeGPT ||
		strings.HasPrefix(normalized, QuotaPoolClaudeGPT+"_") ||
		strings.Contains(normalized, "claude") ||
		strings.Contains(normalized, "gpt") {
		return QuotaPoolClaudeGPT, QuotaPoolClaudeGPTTitle
	}
	return QuotaPoolGemini, QuotaPoolGeminiTitle
}

// QuotaPoolTitle returns the display title for a canonical pool key.
func QuotaPoolTitle(poolKey string) string {
	switch strings.ToLower(strings.TrimSpace(poolKey)) {
	case QuotaPoolGemini:
		return QuotaPoolGeminiTitle
	case QuotaPoolClaudeGPT:
		return QuotaPoolClaudeGPTTitle
	default:
		return ""
	}
}

// IsCanonicalQuotaKey reports whether quotaKey is one of the 4 canonical AGY pool×window keys.
func IsCanonicalQuotaKey(quotaKey string) bool {
	switch strings.ToLower(strings.TrimSpace(quotaKey)) {
	case QuotaKeyGemini5h, QuotaKeyGeminiWeek, QuotaKeyClaudeGPT5h, QuotaKeyClaudeGPTWeek:
		return true
	default:
		return false
	}
}

// CanonicalQuotaBucketForWindow builds the canonical quota key, label, and window length
// for a normalized pool key ("gemini" / "claude_gpt") and window key ("5h" / "week").
func CanonicalQuotaBucketForWindow(poolKey string, windowKey string) (quotaKey string, windowLabel string, windowMinutes int64, ok bool) {
	pool := strings.ToLower(strings.TrimSpace(poolKey))
	title := QuotaPoolTitle(pool)
	if title == "" {
		return "", "", 0, false
	}
	switch strings.ToLower(strings.TrimSpace(windowKey)) {
	case QuotaWindow5hKey:
		return "rate_limit:" + pool + "_" + QuotaWindow5hKey, title + " (5h)", QuotaWindow5hMinutes, true
	case QuotaWindowWeekKey:
		return "rate_limit:" + pool + "_" + QuotaWindowWeekKey, title + " (Weekly)", QuotaWindowWeekMinutes, true
	default:
		return "", "", 0, false
	}
}

// CanonicalQuotaBucket maps an AGY model ID or legacy/canonical quota key plus window length
// to its canonical pool×window quota key, label, and minutes.
func CanonicalQuotaBucket(modelOrKey string, windowMinutes int64) (quotaKey string, windowLabel string, canonicalMinutes int64) {
	poolKey, _ := ResolveQuotaPool(modelOrKey)
	normalized := strings.ToLower(strings.TrimSpace(modelOrKey))
	var isWeekly bool
	switch {
	case strings.HasSuffix(normalized, "_"+QuotaWindowWeekKey):
		isWeekly = true
	case strings.HasSuffix(normalized, "_"+QuotaWindow5hKey):
		isWeekly = false
	default:
		isWeekly = windowMinutes > QuotaWeeklyThresholdMinutes
	}
	windowKey := QuotaWindow5hKey
	if isWeekly {
		windowKey = QuotaWindowWeekKey
	}
	quotaKey, windowLabel, canonicalMinutes, _ = CanonicalQuotaBucketForWindow(poolKey, windowKey)
	return quotaKey, windowLabel, canonicalMinutes
}

package requirements

import (
	"regexp"
	"strings"
)

// Apply the same screen at capture time and before promoting an older step
// to the board. Do not derive reasons from commands or assistant prose.
var sensitiveText = regexp.MustCompile(`(?i)(?:authorization\s*[:=]|bearer\s+[\p{P}\p{S}\s]*(?-i:[A-Za-z0-9._~+/-]+=*)|(?:api[_-]?key|management[_-]?key|password|secret|access[_-]?token)\s*[:=]|\b(?:sk-|gh[pousr]_|github_pat_|eyJ)[a-z0-9_-]{10})`)

// SensitiveSummary detects credentials in model-generated text before clipping.
func SensitiveSummary(text string) bool {
	return sensitiveText.MatchString(text)
}

var secretArgument = regexp.MustCompile(`(?i)(?:--?(?:header|user|password|passwd|token|secret|cookie|api[-_]?key|credentials?|access[-_]?(?:key|token)|refresh[-_]?token|client[-_]?secret|authorization|proxy[-_]?user|management[-_]?key)\b|(?:token|key|secret|passwd|password|cookie|credentials?|authorization)["']?\s*[:=]|://|\$\(|` + "`" + `|[A-Za-z0-9_-]{36,})`)

// SensitiveArgument is shared by shell previews and step blockage summaries.
func SensitiveArgument(text string) bool {
	return SensitiveSummary(text) || secretArgument.MatchString(text)
}

// BlockerSummary handles both new reports and previously stored step facts.
// A board preview must never be derived from a command or raw assistant text.
func BlockerSummary(text string) string {
	text = strings.TrimSpace(text)
	if SensitiveArgument(text) || privateBlocker.MatchString(text) {
		return "摘要包含敏感信息，已隐藏"
	}
	return truncateRunes(text, ProgressSummaryLimit)
}

var privateBlocker = regexp.MustCompile(`(?i)(?:[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]|@|[a-z0-9_-]{32,}|--[a-z0-9]|(?:^|\s)-[uhb]\S*|(?:token|password|passwd|secret|cookie|credentials?|authorization|access[-_ ]?key|api[-_ ]?key|口令|密码|令牌|密钥)["']?\s*[:：=\s])`)

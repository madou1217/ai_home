package upstreamfailure

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
)

const maxResetScanBytes = 64 * 1024

var (
	resetAtPattern       = regexp.MustCompile(`(?i)reset(?:s)?\s+at\s+(\d{4})-(\d{2})-(\d{2})[ t](\d{2}):(\d{2})(?::(\d{2}))?\s*(?:(?:utc|gmt)\s*([+-])\s*(\d{1,2})(?::?(\d{2}))?|utc|gmt|z)?`)
	resetAtZhPattern     = regexp.MustCompile(`(?i)(\d{4})-(\d{2})-(\d{2})[ t](\d{2}):(\d{2})(?::(\d{2}))?\s*(?:(?:utc|gmt)\s*([+-])\s*(\d{1,2})(?::?(\d{2}))?|utc|gmt|z)?\s*(?:重置|恢复|解禁|到期)`)
	bareTimestampPattern = regexp.MustCompile(`(?i)(\d{4})-(\d{2})-(\d{2})[ t](\d{2}):(\d{2})(?::(\d{2}))?\s*(?:utc|gmt)\s*([+-])\s*(\d{1,2})(?::?(\d{2}))?`)
	timezoneTokenPattern = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:utc|gmt|z)(?:[^a-z]|$)`)
	creditsExhaustedRe   = regexp.MustCompile(`(?i)credits?\s+(?:are\s+|have\s+been\s+)?exhausted`)
)

// ResetAtMatch 表示从限流文本解析出的恢复时刻匹配信息。
type ResetAtMatch struct {
	MS          int64
	Length      int
	Text        string
	AtEnd       bool
	HasTimezone bool
	HasVerb     bool
	Complete    bool
}

// ParseResetAtTimestampMatch 按英文/中文/裸时间戳三种模式匹配恢复时刻并取最长结果。
func ParseResetAtTimestampMatch(text string, allowBare bool) (ResetAtMatch, bool) {
	var candidates []ResetAtMatch
	consider := func(indices []int, hasVerb bool) {
		if len(indices) == 0 {
			return
		}
		fullStart, fullEnd := indices[0], indices[1]
		matchedText := text[fullStart:fullEnd]
		sub := extractSubmatches(text, indices)
		ms := timestampMatchToMS(sub)
		if ms <= 0 {
			return
		}
		hasTimezone := timezoneTokenPattern.MatchString(matchedText)
		atEnd := strings.TrimSpace(text[fullEnd:]) == ""
		candidates = append(candidates, ResetAtMatch{
			MS:          ms,
			Length:      len(matchedText),
			Text:        matchedText,
			AtEnd:       atEnd,
			HasTimezone: hasTimezone,
			HasVerb:     hasVerb,
			Complete:    hasTimezone || hasVerb || !atEnd,
		})
	}
	consider(resetAtPattern.FindStringSubmatchIndex(text), false)
	consider(resetAtZhPattern.FindStringSubmatchIndex(text), true)
	if allowBare {
		consider(bareTimestampPattern.FindStringSubmatchIndex(text), false)
	}
	if len(candidates) == 0 {
		return ResetAtMatch{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Length > candidates[j].Length
	})
	return candidates[0], true
}

// ParseResetAtTimestampMS 解析文本中的恢复时刻 epoch 毫秒，无匹配返回 0。
func ParseResetAtTimestampMS(text string, allowBare bool) int64 {
	match, ok := ParseResetAtTimestampMatch(text, allowBare)
	if !ok {
		return 0
	}
	return match.MS
}

func extractSubmatches(text string, indices []int) []string {
	count := len(indices) / 2
	out := make([]string, count)
	for i := 0; i < count; i++ {
		s, e := indices[i*2], indices[i*2+1]
		if s >= 0 && e >= s {
			out[i] = text[s:e]
		}
	}
	return out
}

func timestampMatchToMS(sub []string) int64 {
	if len(sub) < 6 {
		return 0
	}
	year, errY := strconv.Atoi(sub[1])
	month, errMo := strconv.Atoi(sub[2])
	day, errD := strconv.Atoi(sub[3])
	hour, errH := strconv.Atoi(sub[4])
	minute, errMi := strconv.Atoi(sub[5])
	sec := 0
	if len(sub) > 6 && sub[6] != "" {
		sec, _ = strconv.Atoi(sub[6])
	}
	if errY != nil || errMo != nil || errD != nil || errH != nil || errMi != nil {
		return 0
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || sec > 59 {
		return 0
	}
	t := time.Date(year, time.Month(month), day, hour, minute, sec, 0, time.UTC)
	utcMS := t.UnixMilli()
	var offsetMinutes int64
	if len(sub) > 8 && sub[7] != "" && sub[8] != "" {
		offH, _ := strconv.Atoi(sub[8])
		offM := 0
		if len(sub) > 9 && sub[9] != "" {
			offM, _ = strconv.Atoi(sub[9])
		}
		sign := int64(1)
		if sub[7] == "-" {
			sign = -1
		}
		offsetMinutes = sign * int64(offH*60+offM)
	}
	return utcMS - offsetMinutes*60*1000
}

// IsCreditsExhaustedMessage 识别 CodeBuddy 国际站无恢复时刻的额度硬耗尽错误。
func IsCreditsExhaustedMessage(message string) bool {
	text := strings.ToLower(strings.TrimSpace(message))
	if !creditsExhaustedRe.MatchString(text) {
		return false
	}
	return strings.Contains(text, "add-on packs") ||
		strings.Contains(text, "purchase") ||
		strings.Contains(text, "profile/usage")
}

// responseResetRetryAfter extracts an explicit reset timestamp from a CodeBuddy
// family error response. The family carries it in localized text (English
// "will reset at ...", Chinese "将在 ... 重置") inside either the Tencent
// envelope or a standard OpenAI error body, not consistently in Retry-After.
func responseResetRetryAfter(envelope Envelope, body []byte, observedAt time.Time) time.Duration {
	resetAtMS := ParseResetAtTimestampMS(responseMessageText(envelope, body), false)
	if resetAtMS <= 0 {
		return 0
	}
	now := observedAt
	if now.IsZero() {
		now = time.Now()
	}
	waitMS := resetAtMS - now.UnixMilli()
	if waitMS <= 0 {
		return 0
	}
	wait := time.Duration(waitMS) * time.Millisecond
	if wait > runtimecore.MaxCooldownHint {
		return runtimecore.MaxCooldownHint
	}
	return wait
}

func responseMessageText(envelope Envelope, body []byte) string {
	parts := make([]string, 0, 8)
	budget := maxResetScanBytes
	appendPart := func(value string) {
		if value == "" || budget <= 0 {
			return
		}
		if len(value) > budget {
			value = value[:budget]
		}
		parts = append(parts, value)
		budget -= len(value)
	}
	appendPart(envelope.Message)
	var parsed any
	if err := json.Unmarshal(body, &parsed); err == nil {
		collectJSONStrings(parsed, appendPart, 0)
	} else if len(body) > 0 {
		appendPart(string(body))
	}
	return strings.Join(parts, "\n")
}

func collectJSONStrings(value any, appendPart func(string), depth int) {
	if depth > 8 {
		return
	}
	switch typed := value.(type) {
	case string:
		appendPart(typed)
	case []any:
		for _, item := range typed {
			collectJSONStrings(item, appendPart, depth+1)
		}
	case map[string]any:
		for _, item := range typed {
			collectJSONStrings(item, appendPart, depth+1)
		}
	}
}

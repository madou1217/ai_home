package main

import (
	"fmt"
	"strings"
	"time"
)

// formatChineseDayPeriodClock 把时间点格式化为「一目了然的中文日序 + 时段 + 时刻」，
// 例如：今日下午 16:45、今晚 20:15、明日凌晨 00:00、明日上午 09:40、明日下午 14:49、01-06 晚间 23:11。
func formatChineseDayPeriodClock(target time.Time, now time.Time) string {
	if target.IsZero() || target.UnixMilli() <= 0 {
		return ""
	}
	loc := now.Location()
	local := target.In(loc)
	nowLocal := now.In(loc)
	today0 := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	target0 := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	diffDays := int(target0.Sub(today0) / (24 * time.Hour))

	hour := local.Hour()
	period := "晚间"
	switch {
	case hour < 6:
		period = "凌晨"
	case hour < 12:
		period = "上午"
	case hour == 12:
		period = "中午"
	case hour < 18:
		period = "下午"
	}
	clock := local.Format("15:04")
	switch diffDays {
	case 0:
		if period == "晚间" {
			return "今晚 " + clock
		}
		return "今日" + period + " " + clock
	case 1:
		return "明日" + period + " " + clock
	case 2:
		return "后日" + period + " " + clock
	case -1:
		return "昨日" + period + " " + clock
	default:
		return local.Format("01-02") + " " + period + " " + clock
	}
}

// quotaResetText is shared by the account list and provider usage views. It
// renders facts, not placeholders or a reset inferred from stale relative text.
func quotaResetText(label string, at time.Time, now time.Time) string {
	if at.IsZero() || at.UnixMilli() <= 0 {
		return ""
	}
	prefix := "↻ "
	if label = strings.TrimSpace(label); label != "" {
		prefix += label + "  "
	}
	return prefix + formatChineseDayPeriodClock(at, now) + " · " + quotaResetRemaining(at, now)
}

func quotaResetRemaining(at time.Time, now time.Time) string {
	d := at.Sub(now)
	if d <= 0 {
		return "已到期，待同步"
	}
	minutes := int64(d / time.Minute)
	if d%time.Minute != 0 {
		minutes++
	}
	days, hours, rest := minutes/(24*60), minutes/60%24, minutes%60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%dd%dh后", days, hours)
	case days > 0:
		return fmt.Sprintf("%dd后", days)
	case hours > 0 && rest > 0:
		return fmt.Sprintf("%dh%dm后", hours, rest)
	case hours > 0:
		return fmt.Sprintf("%dh后", hours)
	default:
		return fmt.Sprintf("%dm后", rest)
	}
}

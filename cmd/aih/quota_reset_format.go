package main

import (
	"fmt"
	"strings"
	"time"
)

// quotaResetText is shared by the account list and provider usage views. It
// renders facts, not placeholders or a reset inferred from stale relative text.
func quotaResetText(label string, at time.Time, now time.Time) string {
	if at.IsZero() || at.UnixMilli() <= 0 {
		return ""
	}
	local := at.In(now.Location())
	layout := "01-02 15:04"
	if local.Year() == now.Year() && local.YearDay() == now.YearDay() {
		layout = "15:04"
	}
	prefix := "↻ "
	if label = strings.TrimSpace(label); label != "" {
		prefix += label + "  "
	}
	return prefix + local.Format(layout) + " · " + quotaResetRemaining(at, now)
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

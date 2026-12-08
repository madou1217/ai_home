package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	lsPercentFloorEpsilon = 1e-9
	lsFiveHourWindow      = 5 * time.Hour
	lsWeeklyWindow        = 7 * 24 * time.Hour
	lsThirtyDayWindow     = 30 * 24 * time.Hour
)

// truncateLSPercent 按向下截断保留整数百分比，不做四舍五入；
// 加极小容差避免 0.29*100=28.999999999999996 这类浮点表示误差把精确整数压低 1%。
func truncateLSPercent(pct float64) int {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct <= 0 {
		return 0
	}
	if pct >= 100 {
		return 100
	}
	value := int(math.Floor(pct + lsPercentFloorEpsilon))
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func formatLSPercent(pct float64) string {
	return fmt.Sprintf("%d%%", truncateLSPercent(pct))
}

func lsResetAtMS(value *float64) int64 {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value <= 0 {
		return 0
	}
	return int64(math.Trunc(*value))
}

// lsResetProgressPie 用实心占比表示距窗口重置的剩余时间进度：
// 例如 5h 窗口 1h 后重置（20% 实心 / 80% 空心）显示 ◔；已重置或未启动显示 ○，满窗显示 ●。
func lsResetProgressPie(resetAtMS int64, window time.Duration, now time.Time) string {
	if window <= 0 {
		return ""
	}
	if resetAtMS <= 0 {
		return "○"
	}
	remaining := time.UnixMilli(resetAtMS).Sub(now)
	if remaining <= 0 {
		return "○"
	}
	ratio := float64(remaining) / float64(window)
	if ratio > 1 {
		ratio = 1
	}
	switch {
	case ratio < 0.125:
		return "○"
	case ratio < 0.375:
		return "◔"
	case ratio < 0.625:
		return "◑"
	case ratio < 0.875:
		return "◕"
	default:
		return "●"
	}
}

func formatLSWindowQuota(
	label string,
	pct float64,
	window time.Duration,
	resetAtMS int64,
	now time.Time,
) string {
	formattedPct := formatLSPercent(pct)
	if pie := lsResetProgressPie(resetAtMS, window, now); pie != "" {
		return fmt.Sprintf("%s %s: %s", pie, label, formattedPct)
	}
	return fmt.Sprintf("%s: %s", label, formattedPct)
}

func lsWindowDuration(label string, minutes int) time.Duration {
	if minutes > 0 {
		return time.Duration(minutes) * time.Minute
	}
	if parsed, ok := parseLSMinutes(label); ok {
		return time.Duration(parsed) * time.Minute
	}
	normalized := strings.ToLower(strings.TrimSpace(label))
	switch normalized {
	case "5h", "five_hour", "five_hour_window":
		return lsFiveHourWindow
	case "week", "weekly", "7d", "7days", "seven_day", "seven_day_window":
		return lsWeeklyWindow
	case "30d", "30days", "monthly", "monthly_quota":
		return lsThirtyDayWindow
	}
	if strings.HasSuffix(normalized, "days") {
		if days, err := strconv.Atoi(strings.TrimSuffix(normalized, "days")); err == nil && days > 0 {
			return time.Duration(days) * 24 * time.Hour
		}
	}
	if strings.HasSuffix(normalized, "d") {
		if days, err := strconv.Atoi(strings.TrimSuffix(normalized, "d")); err == nil && days > 0 {
			return time.Duration(days) * 24 * time.Hour
		}
	}
	if strings.HasSuffix(normalized, "h") {
		if hours, err := strconv.Atoi(strings.TrimSuffix(normalized, "h")); err == nil && hours > 0 {
			return time.Duration(hours) * time.Hour
		}
	}
	return 0
}

package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// of_motion.go：全站宋瓷美学动效、呼吸节律与自然中文时间原语。
// 为 Clip Studio / Todo Studio / 通用 Workbench 提供统一的：
//   1. Cubic Ease-Out 丝滑进度条与入场展开动效（25fps）；
//   2. 温润青瓷呼吸状态灯（实时同步 / 实时监听活态脉冲，绝不刺眼闪烁）；
//   3. 带余量进度微线的操作反馈 Toast 胶囊；
//   4. 统一的自然中文精准时钟与相对时间组合（彻底杜绝只看相对时间或无时间列）。

// ofEaseOutCubic 返回 [0, 1] 区间的柔和减速缓动曲线值。
func ofEaseOutCubic(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	inv := 1.0 - t
	return 1.0 - inv*inv*inv
}

// ofRevealProgress 计算从 start 开始在 duration 内的缓动进度 [0, 1] 及是否仍在动画中。
func ofRevealProgress(start, now time.Time, duration time.Duration) (float64, bool) {
	if !terminalMotionEnabled() || start.IsZero() || duration <= 0 {
		return 1.0, false
	}
	elapsed := now.Sub(start)
	if elapsed <= 0 {
		return 0.05, true
	}
	if elapsed >= duration {
		return 1.0, false
	}
	return ofEaseOutCubic(float64(elapsed) / float64(duration)), true
}

// ofSmoothProgressBar 渲染带丝滑缓动展开效果的宋瓷进度条（支持分节微粒末尾 ╸）。
func ofSmoothProgressBar(p pickerPalette, ratio float64, width int, rgb [3]int, reveal float64) string {
	if width <= 0 {
		return ""
	}
	r := ratio * reveal
	if r < 0 {
		r = 0
	}
	if r > 1 {
		r = 1
	}
	exact := r * float64(width)
	full := int(exact)
	if full > width {
		full = width
	}
	frac := exact - float64(full)
	var b strings.Builder
	if full > 0 {
		b.WriteString(ofInk(p, strings.Repeat("━", full), rgb))
	}
	rem := width - full
	if rem > 0 && frac >= 0.35 {
		b.WriteString(ofInk(p, "╸", rgb))
		rem--
	}
	if rem > 0 {
		b.WriteString(ofRaw(p, strings.Repeat("─", rem), ofLineRGB(p)))
	}
	return b.String()
}

// ofLivePulseBadge 渲染带有温润青瓷呼吸光晕的活态状态徽章（如「WebUI 实时同步」「实时监听中」）。
func ofLivePulseBadge(p pickerPalette, label string, frame int, rgb [3]int) string {
	if p.depth == depthNone {
		return "● " + label
	}
	phase := 0.5 + 0.5*math.Sin(float64(frame)*0.45)
	if !terminalMotionEnabled() {
		phase = 0.75
	}
	cal := ofRGB(p, rgb)
	dotRGB := mixRGB(p.bgBase(), cal, 0.45+0.55*phase)
	orb := "●"
	if terminalMotionEnabled() && phase < 0.28 {
		orb = "◉"
	}
	return ofFG(p, dotRGB) + orb + "\x1b[39m " + ofInk(p, label, rgb)
}

// ofSpinnerGlyph 返回丝滑盲文微旋符号（用于刷新或加载状态）。
func ofSpinnerGlyph(frame int) string {
	glyphs := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	if frame < 0 {
		frame = -frame
	}
	return glyphs[frame%len(glyphs)]
}

// ofAnimatedToast 渲染带柔光余量微点的操作反馈胶囊，让复制/置顶/切换完成具有精致触感。
func ofAnimatedToast(p pickerPalette, msg string, tone ofTone, now, until time.Time, total time.Duration) string {
	if strings.TrimSpace(msg) == "" || !now.Before(until) {
		return ""
	}
	rgb := ofGood
	icon := "✦"
	switch tone {
	case ofToneWarn:
		rgb = ofWarn
		icon = "◐"
	case ofToneBad:
		rgb = ofBad
		icon = "✕"
	case ofTonePink:
		rgb = ofPink
		icon = "◆"
	}
	remain := until.Sub(now)
	ratio := 1.0
	if total > 0 {
		ratio = float64(remain) / float64(total)
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
	}
	// 末尾 350ms 柔和淡出
	if p.depth != depthNone && terminalMotionEnabled() && ratio < 0.16 {
		fade := mixRGB(p.bgBase(), ofRGB(p, rgb), 0.35+ratio*4.0)
		return ofFG(p, fade) + icon + " " + msg + "\x1b[39m"
	}
	return ofPill(p, icon+" "+msg, rgb)
}

// ofExactChineseTime 返回一目了然的精准中文时钟（如「今日晚间 19:43」「昨日上午 10:15」「01-01 21:05」）。
func ofExactChineseTime(tsMs int64, now time.Time) string {
	if tsMs <= 0 {
		return "—"
	}
	t := time.UnixMilli(tsMs).In(now.Location())
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, now.Location())
	target := time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location())
	days := int(today.Sub(target).Hours() / 24)
	period := ofChinesePeriod(t.Hour())
	hhmm := t.Format("15:04")
	switch days {
	case 0:
		return "今日" + period + " " + hhmm
	case 1:
		return "昨日" + period + " " + hhmm
	case 2:
		return "前日" + period + " " + hhmm
	default:
		if y1 == y2 {
			return t.Format("01-02") + " " + period + " " + hhmm
		}
		return t.Format("2006-01-02") + " " + hhmm
	}
}

// ofCompactChineseTime 返回适合紧凑列表右侧的精准时钟（如「今日 19:43」「昨日 10:15」「01-01 21:05」）。
func ofCompactChineseTime(tsMs int64, now time.Time) string {
	if tsMs <= 0 {
		return "—"
	}
	t := time.UnixMilli(tsMs).In(now.Location())
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, now.Location())
	target := time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location())
	days := int(today.Sub(target).Hours() / 24)
	hhmm := t.Format("15:04")
	switch days {
	case 0:
		return "今日 " + hhmm
	case 1:
		return "昨日 " + hhmm
	default:
		return t.Format("01-02") + " " + hhmm
	}
}

// ofRelativeAgeCN 返回简洁自然的中文相对时长（刚刚 / 3 分钟前 / 2 小时前 / 3 天前）。
func ofRelativeAgeCN(tsMs int64, now time.Time) string {
	if tsMs <= 0 {
		return ""
	}
	t := time.UnixMilli(tsMs)
	diff := now.Sub(t)
	if diff < 0 {
		diff = 0
	}
	switch {
	case diff < time.Minute:
		return "刚刚"
	case diff < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(diff.Minutes()))
	case diff < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(diff.Hours()))
	case diff < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(diff.Hours()/24))
	default:
		return t.In(now.Location()).Format("2006-01-02")
	}
}

// ofDayGroupHeaderCN 返回按天分组的优雅中文标题（今天 · 2027-01-02 / 昨天 · 2027-01-01 / 01-01 周五）。
func ofDayGroupHeaderCN(tsMs int64, now time.Time) string {
	if tsMs <= 0 {
		return "更早"
	}
	t := time.UnixMilli(tsMs).In(now.Location())
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, now.Location())
	target := time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location())
	days := int(today.Sub(target).Hours() / 24)
	dateStr := t.Format("2006-01-02")
	switch days {
	case 0:
		return "今天 · " + dateStr
	case 1:
		return "昨天 · " + dateStr
	case 2:
		return "前天 · " + dateStr
	default:
		weekdays := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
		return dateStr + " · " + weekdays[int(t.Weekday())]
	}
}

// ofHUDCardInnerWidth 返回 newCLIHUD / ofLayout 卡片内行的真实可用列宽，防止任何宽度下出现右缘 `...` 截断。
func ofHUDCardInnerWidth(termWidth int) int {
	safeW := termWidth
	if safeW > 114 {
		safeW = 114
	}
	if safeW > 8 && safeW >= termWidth-1 {
		safeW = termWidth - 1
	}
	// ofLayout 两侧各留 2 列外边距，card 边框 `│ ` 与 ` │` 各占 2 列 → 总计 8 列
	inner := safeW - 8
	if inner < 36 {
		inner = 36
	}
	return inner
}

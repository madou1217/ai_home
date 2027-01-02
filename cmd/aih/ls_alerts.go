package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// ls_alerts.go：账号池严谨额度口径归因与顶部可交互轮播警示栏。
// 核心原则：
//   1. 绝不把单一模型池/窗口（如 Antigravity 的 Claude&Codex 周额度 0%）笼统误报为「账号只剩 0%」；
//      必须精准指明具体的模型池与时间窗口（例如 `Antigravity #1 · Claude&Codex 周 0%`）。
//   2. 汇总当前作用域下所有需留意/限流/耗尽/紧张的账号按严重度排序，自动 3.5s 轮播，
//      同时支持鼠标点击 ‹ / › 手动切换、点击警示条或按 `!` 直接跳转该账号并打开账号详情工作室。

const lsAlertRotateInterval = 3500 * time.Millisecond

type lsAlertItem struct {
	AccountKey   string
	Provider     string
	CLIAccountID int64
	Severity     int // 0=认证失效/需处理, 1=限流中, 2=具体池耗尽(0%), 3=具体池紧张(<=20%)
	Tone         [3]int
	Icon         string
	Summary      string
	DetailReason string
	SortPct      float64
}

// lsHumanQuotaPool 把内部池键归一成自然清晰的人类可读池名。
func lsHumanQuotaPool(raw string) string {
	key := strings.TrimSpace(raw)
	if key == "" {
		return ""
	}
	lower := strings.ToLower(key)
	switch {
	case lower == "claude_gpt" || lower == "claude&codex" || lower == "claude_codex" || strings.HasPrefix(lower, "claude_gpt_"):
		return "Claude&Codex"
	case lower == "gemini":
		return "Gemini"
	case lower == "gemini_pro":
		return "Gemini Pro"
	case lower == "gemini_flash":
		return "Gemini Flash"
	case lower == "gemini_fable":
		return "Gemini Fable"
	case strings.HasPrefix(lower, "gemini_"):
		rest := strings.TrimPrefix(key, "gemini_")
		rest = strings.ReplaceAll(rest, "_", " ")
		if rest == "" {
			return "Gemini"
		}
		return "Gemini " + strings.ToUpper(rest[:1]) + rest[1:]
	default:
		clean := strings.ReplaceAll(key, "_", " ")
		return lsCleanLine(clean)
	}
}

// lsHumanQuotaWindow 把窗口键转成紧凑或详尽的中文口径。
func lsHumanQuotaWindow(raw string, compact bool) string {
	w := strings.ToLower(strings.TrimSpace(raw))
	switch w {
	case "5h", "5hr", "5hour", "5 hours", "5 小时":
		return "5h"
	case "week", "7d", "weekly", "周", "周期", "周额度":
		if compact {
			return "周"
		}
		return "周额度"
	case "month", "30d", "monthly", "月", "月额度":
		if compact {
			return "月"
		}
		return "月额度"
	case "day", "1d", "24h", "daily", "日", "日额度":
		if compact {
			return "日"
		}
		return "日额度"
	case "credits", "credit", "积分":
		return "积分"
	case "quota", "cycle", "":
		return "周期"
	default:
		return strings.TrimSpace(raw)
	}
}

// lsQuotaLabel 生成严谨、不歧义的「模型池 + 时间窗口」展示名。
func lsQuotaLabel(poolKey, window string, totalPools int, compact bool) string {
	pool := lsHumanQuotaPool(poolKey)
	win := lsHumanQuotaWindow(window, compact)
	if pool != "" && totalPools > 1 {
		if compact {
			return pool + " " + win
		}
		return pool + " · " + win
	}
	if pool != "" && win == "周期" {
		return pool
	}
	if pool != "" && strings.ToLower(pool) != strings.ToLower(win) {
		if compact {
			return pool + " " + win
		}
		return pool + " · " + win
	}
	return win
}

// lsCompactQuotaName 把详尽标签（如 `Claude&Codex · 周额度`）压缩成警示栏紧凑名（`Claude&Codex 周`）。
func lsCompactQuotaName(label string) string {
	s := strings.TrimSpace(label)
	s = strings.ReplaceAll(s, " · ", " ")
	s = strings.ReplaceAll(s, "周额度", "周")
	s = strings.ReplaceAll(s, "月额度", "月")
	s = strings.ReplaceAll(s, "日额度", "日")
	return lsCleanLine(s)
}

// lsCollectAlerts 汇总当前 Provider 视图下所有需要留意的警示账号（精准归因，绝不笼统误报）。
func lsCollectAlerts(m *lsScreenModel, now time.Time) []lsAlertItem {
	if m == nil || m.data == nil {
		return nil
	}
	base := lsBaseAccounts(m.data)
	alerts := make([]lsAlertItem, 0, 8)
	for _, a := range base {
		if a == nil || a.APIKeyMode || !a.Configured || !a.Account.Enabled {
			continue
		}
		if m.provider != "" && a.Account.Provider != m.provider {
			continue
		}
		brand := ofBrandOf(a.Account.Provider).name
		prefix := fmt.Sprintf("%s #%d", brand, a.Account.CLIAccountID)
		key := lsAccountKey(a)
		activity := lsAccountActivity(a, m.activities)
		bucket := lsStatusBucket(a, activity)

		// 1. 认证失效 / 需处理（最高优先级）
		if bucket == "error" {
			reason := "需处理"
			rtNorm := a.Runtime.normalized()
			switch {
			case strings.Contains(rtNorm, "auth") || strings.Contains(rtNorm, "reauth") || strings.Contains(rtNorm, "unauth"):
				reason = "认证失效"
			case strings.TrimSpace(a.Runtime.Reason) != "":
				reason = lsCleanLine(a.Runtime.Reason)
			case len(a.Throttle) > 0:
				reason = lsShortThrottle(a.Throttle[0])
			}
			alerts = append(alerts, lsAlertItem{
				AccountKey:   key,
				Provider:     a.Account.Provider,
				CLIAccountID: a.Account.CLIAccountID,
				Severity:     0,
				Tone:         ofBad,
				Icon:         "✕",
				Summary:      prefix + " · " + reason,
				DetailReason: reason,
				SortPct:      -1,
			})
			continue
		}

		// 2. 限流中（带自然中文今日/明日上午下午恢复时间）
		if bucket == "throttled" {
			reason := "限流中"
			if len(a.Throttle) > 0 {
				reason = lsShortThrottle(a.Throttle[0])
			}
			alerts = append(alerts, lsAlertItem{
				AccountKey:   key,
				Provider:     a.Account.Provider,
				CLIAccountID: a.Account.CLIAccountID,
				Severity:     1,
				Tone:         ofWarn,
				Icon:         "◐",
				Summary:      prefix + " · " + reason,
				DetailReason: reason,
				SortPct:      0,
			})
			continue
		}

		// 3. 具体额度池/窗口耗尽或紧张（精准标注具体哪一个池/窗口，而非笼统说整个账号 0%）
		quotas := lsStructuredQuotas(a)
		if len(quotas) == 0 {
			continue
		}
		tight := quotas[0] // lsStructuredQuotas 已按 remaining 升序排列
		if tight.remaining > 20 {
			continue
		}
		pct := truncateLSPercent(tight.remaining)
		qName := lsCompactQuotaName(tight.label)
		if qName == "" {
			qName = "额度"
		}
		resetHint := ""
		if tight.resetAtMS > 0 {
			resetHint = quotaResetText("", time.UnixMilli(tight.resetAtMS), now)
		}

		// 判断是全部池耗尽还是仅部分模型池耗尽
		healthyOthers := 0
		for _, q := range quotas[1:] {
			if q.remaining > 0 {
				healthyOthers++
			}
		}

		sev := 3
		if pct == 0 {
			sev = 2
		}
		summary := fmt.Sprintf("%s · %s %d%%", prefix, qName, pct)
		detailReason := fmt.Sprintf("%s 剩余 %d%%", tight.label, pct)
		if pct == 0 && healthyOthers > 0 {
			detailReason = fmt.Sprintf("%s 已耗尽（其余 %d 个窗口仍可用）", tight.label, healthyOthers)
		}
		if resetHint != "" {
			detailReason += " · " + resetHint
		}
		alerts = append(alerts, lsAlertItem{
			AccountKey:   key,
			Provider:     a.Account.Provider,
			CLIAccountID: a.Account.CLIAccountID,
			Severity:     sev,
			Tone:         ofWarn,
			Icon:         "!",
			Summary:      summary,
			DetailReason: detailReason,
			SortPct:      tight.remaining,
		})
	}

	sort.SliceStable(alerts, func(i, j int) bool {
		if alerts[i].Severity != alerts[j].Severity {
			return alerts[i].Severity < alerts[j].Severity
		}
		if alerts[i].SortPct != alerts[j].SortPct {
			return alerts[i].SortPct < alerts[j].SortPct
		}
		if alerts[i].Provider != alerts[j].Provider {
			return alerts[i].Provider < alerts[j].Provider
		}
		return alerts[i].CLIAccountID < alerts[j].CLIAccountID
	})
	return alerts
}

// lsRenderAlertTicker 渲染右对齐的可交互轮播警示控件（‹ [! 文案 1/N ↗] ›），并返回精确点击热区。
func lsRenderAlertTicker(p pickerPalette, m *lsScreenModel, alerts []lsAlertItem, maxW, rightEdgeX, rowY int) (string, []lsHit) {
	if len(alerts) == 0 || maxW < 22 {
		m.activeAlertKey = ""
		return "", nil
	}
	idx := m.alertIdx % len(alerts)
	if idx < 0 {
		idx += len(alerts)
	}
	cur := alerts[idx]
	m.activeAlertKey = cur.AccountKey

	showNav := len(alerts) > 1 && maxW >= 34
	counterStr := ""
	if len(alerts) > 1 {
		counterStr = fmt.Sprintf(" %d/%d", idx+1, len(alerts))
	}
	suffix := counterStr + " ↗"
	// 为左右 ‹ ›（各 2 列）与胶囊内边距（2 列）预留预算
	navReserve := 0
	if showNav {
		navReserve = 4
	}
	pillBudget := maxInt(14, maxW-navReserve-2)
	bodyText := cur.Icon + " " + cur.Summary
	maxBody := maxInt(8, pillBudget-displayWidth(suffix))
	bodyText = ofCut(bodyText, maxBody)
	pill := ofPill(p, bodyText+suffix, cur.Tone)
	pillW := ofSize(pill)

	if !showNav {
		startX := rightEdgeX - pillW
		return pill, []lsHit{{x: startX, y: rowY, width: pillW, action: "alert-jump", provider: cur.AccountKey}}
	}

	prevBtn := ofDimText(p, "‹")
	nextBtn := ofDimText(p, "›")
	combined := prevBtn + " " + pill + " " + nextBtn
	totalW := 2 + pillW + 2
	startX := rightEdgeX - totalW
	hits := []lsHit{
		{x: startX, y: rowY, width: 2, action: "alert-prev"},
		{x: startX + 2, y: rowY, width: pillW, action: "alert-jump", provider: cur.AccountKey},
		{x: startX + 2 + pillW, y: rowY, width: 2, action: "alert-next"},
	}
	return combined, hits
}

// jumpToAlert 点击警示栏或按 `!` 时直达目标警示账号并打开其交互式详情工作室。
func (m *lsScreenModel) jumpToAlert(accountKey string) bool {
	if strings.TrimSpace(accountKey) == "" || m.data == nil {
		return false
	}
	var target *lsAccount
	for _, a := range lsBaseAccounts(m.data) {
		if lsAccountKey(a) == accountKey {
			target = a
			break
		}
	}
	if target == nil {
		return false
	}
	// 若当前 Provider 筛选排除了目标账号，则切到目标 Provider；保留同一 Provider 范围。
	if m.provider != "" && m.provider != target.Account.Provider {
		m.provider = target.Account.Provider
	}
	// 检查目标账号在当前筛选下是否可见；不可见时平滑切回「全部」并清空阻塞查询。
	visible := false
	for _, a := range m.flatAccounts() {
		if lsAccountKey(a) == accountKey {
			visible = true
			break
		}
	}
	if !visible {
		m.tab = 0
		m.query = ""
	}
	m.selectedKey = accountKey
	m.detail = true
	m.help = false
	m.editing = false
	m.detailConfirmAction = ""
	m.offset = 0
	m.freeScroll = false
	return true
}

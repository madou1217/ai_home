package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ls_view.go：aih ls 的整屏渲染（OpenFactory「Accounts」版式）。
// 顶栏：■ AI Home 账号 + 右侧状态点；左侧导航栏：Provider 可用数 / 状态分布；
// 主列：粗体标题 + 最紧张账号提示 + 列头（5 小时 / 周期），每个 Provider 一张细线卡片，
// 账号一行：状态符号 · #ID · 身份 · 套餐 · 两条细线额度条 · 右侧状态；底栏纯文字键位。

var lsWindowRE = regexp.MustCompile(`(?i)(\d+\s*h|\d+\s*d|week|month|周|月)\s*:\s*(\d+)%`)

type lsWindowPair struct {
	short, long *float64
}

// lsWindowsOf 从已格式化的额度文案中取「短窗口（小时）」与「长窗口（天 / 周 / 月）」的最小余量；
// 只有单一额度桶的账号放在长窗口列，无数据返回空。
func lsWindowsOf(a *lsAccount) lsWindowPair {
	text := strings.TrimSpace(a.UsageLabel)
	if text == "" {
		text = strings.Join(a.UsageVariants, " · ")
	}
	var pair lsWindowPair
	// Prefer structured windows. Parsing a rotated human summary can conflate
	// model pools or silently put a short window under the long-window heading.
	takeWindow := func(label string, seconds int64, pct *float64) {
		if pct == nil {
			return
		}
		slot := &pair.long
		if seconds > 0 && seconds <= 24*3600 || strings.HasSuffix(strings.ToLower(label), "h") {
			slot = &pair.short
		}
		if *slot == nil || *pct < **slot {
			value := *pct
			*slot = &value
		}
	}
	doc := parseLSUsageDocument(a.Account.Snapshot)
	for _, group := range doc.QuotaGroups {
		for _, bucket := range group.Buckets {
			takeWindow(bucket.Window, 0, bucket.RemainingPct)
		}
	}
	for _, entry := range a.Account.Usage {
		if entry.RemainingBPS != nil && entry.WindowSeconds > 0 {
			value := float64(*entry.RemainingBPS) / 100
			takeWindow(entry.Bucket, entry.WindowSeconds, &value)
		}
	}
	if pair.short != nil || pair.long != nil {
		return pair
	}
	take := func(slot **float64, v float64) {
		if *slot == nil || v < **slot {
			value := v
			*slot = &value
		}
	}
	for _, m := range lsWindowRE.FindAllStringSubmatch(text, -1) {
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		unit := strings.ToLower(strings.ReplaceAll(m[1], " ", ""))
		if strings.HasSuffix(unit, "h") {
			take(&pair.short, v)
		} else {
			take(&pair.long, v)
		}
	}
	if pair.short == nil && pair.long == nil {
		if pct, ok := lsFirstPercentIn(text); ok {
			v := float64(pct)
			pair.long = &v
		} else if a.RemainingPct != nil {
			v := *a.RemainingPct
			pair.long = &v
		}
	}
	return pair
}

type lsViewLayout struct {
	identity, plan, meter, end int
	meters                     int
}

func resolveLSView(inner int) lsViewLayout {
	l := lsViewLayout{plan: 9, end: 10}
	fixed := 2 + 6 + l.plan + l.end + 1
	switch {
	case inner >= 92:
		l.meters = 2
		l.meter = maxInt(6, minInt(12, (inner-fixed-24)/2-6))
	case inner >= 70:
		l.meters = 1
		l.meter = 8
	default:
		l.meters = 0
		l.plan = 0
	}
	l.identity = inner - fixed - l.meters*(l.meter+6)
	if l.plan == 0 {
		l.identity += 9
	}
	if l.identity < 10 {
		l.identity = 10
	}
	return l
}

func lsMeterCell(p pickerPalette, v *float64, provider string, cells int) string {
	if v == nil {
		return ofPad(ofDimText(p, "–"), cells+5)
	}
	from, to := ofHeat(*v, provider)
	return ofMeter(p, *v, cells, from, to) + " " + ofLeft(ofPercent(p, *v), 4)
}

// lsStatus 返回账号行的状态符号与右侧状态文字（互斥，最需要人的优先）。
func lsStatus(p pickerPalette, a *lsAccount, activity lsActivity, frame int) (string, string) {
	switch {
	case a.RuntimeBlocked:
		label := "不可用"
		if a.Runtime.normalized() == "auth_invalid" {
			label = "认证失效"
		}
		return ofInk(p, "✕", ofBad), ofInk(p, label, ofBad)
	case a.QuotaStatus == "exhausted":
		return ofInk(p, "✕", ofBad), ofInk(p, "额度耗尽", ofBad)
	case len(a.Throttle) > 0:
		return ofInk(p, "◐", ofWarn), ofInk(p, lsShortThrottle(a.Throttle[0]), ofWarn)
	case !a.Account.Enabled:
		return ofDimText(p, "○"), ofDimText(p, "已停用")
	case !a.Configured:
		return ofInk(p, "○", ofWarn), ofInk(p, "待登录", ofWarn)
	case a.Runtime.normalized() == "unknown":
		label := "未观测"
		if a.RuntimePending {
			label = "待同步"
		} else if a.RuntimeReadFailed {
			label = "状态未知"
		}
		return ofDimText(p, "○"), ofDimText(p, label)
	case activity.InFlight > 0:
		return ofSpinner(p, frame), ofInk(p, "请求中", ofPink)
	}
	end := ""
	switch {
	case a.DuplicateOf > 0:
		end = ofInk(p, fmt.Sprintf("重复 #%d", a.DuplicateOf), ofWarn)
	case a.Account.IsDefault:
		end = ofInk(p, "默认", ofPink)
	case a.IsMobile:
		end = ofDimText(p, "手机")
	}
	return ofInk(p, "●", ofGood), end
}

func lsIdentityText(p pickerPalette, a *lsAccount, rotation int) string {
	var primary, secondary string
	if a.APIKeyMode {
		name := meaningfulLSName(a.Account.DisplayName, a.Account.Provider)
		host := lsHost(a.BaseURL)
		switch {
		case name != "" && host != "" && !strings.EqualFold(name, host):
			primary, secondary = name, host
		case host != "":
			primary = host
		case name != "":
			primary = name
		default:
			primary = "API Key"
		}
	} else {
		if len(a.IdentityVariants) > 0 {
			primary = a.IdentityVariants[rotation%len(a.IdentityVariants)]
		}
		for _, candidate := range []string{a.Account.Email, a.Account.DisplayName} {
			if primary == "" {
				primary = candidate
			}
		}
		if primary == "" {
			primary = "未识别身份"
		}
		if name := meaningfulLSName(a.Account.DisplayName, a.Account.Provider); name != "" && !strings.Contains(primary, name) {
			secondary = name
		}
	}
	out := lsCleanLine(primary)
	if secondary != "" {
		out += "  " + ofDimText(p, lsCleanLine(secondary))
	}
	return out
}

func lsViewRow(p pickerPalette, l lsViewLayout, a *lsAccount, activity lsActivity, rotation, frame, inner int) string {
	sign, end := lsStatus(p, a, activity, frame)
	id := ofInk(p, "#"+strconv.FormatInt(a.Account.CLIAccountID, 10), ofDim)
	row := sign + " " + ofPad(id, 6) + ofPad(ofCut(lsIdentityText(p, a, rotation), l.identity-1), l.identity)
	if l.plan > 0 {
		plan := ""
		switch {
		case a.PlanLabel != "":
			plan = ofDimText(p, lsCleanLine(a.PlanLabel))
		case a.APIKeyMode:
			plan = ofDimText(p, "API")
		}
		row += ofPad(ofCut(plan, l.plan-1), l.plan)
	}
	if l.meters > 0 {
		area := l.meters * (l.meter + 6)
		switch {
		case a.APIKeyMode:
			note := "API Key 模式"
			if a.MaskedKey != "" {
				note += " · " + a.MaskedKey
			}
			row += ofPad(ofDimText(p, ofCut(note, area-1)), area)
		case !a.Configured:
			row += ofPad(ofDimText(p, "登录后查询额度"), area)
		default:
			w := lsWindowsOf(a)
			if l.meters == 2 {
				row += lsMeterCell(p, w.short, a.Account.Provider, l.meter) + " " + lsMeterCell(p, w.long, a.Account.Provider, l.meter) + " "
			} else {
				worst := w.long
				if w.short != nil && (worst == nil || *w.short < *worst) {
					worst = w.short
				}
				row += lsMeterCell(p, worst, a.Account.Provider, l.meter) + " "
			}
		}
	}
	return ofEnds(row, end, inner)
}

func lsViewHelp(p pickerPalette, width int, back, remote bool) []string {
	keys := []pickerKeyLabel{
		{"Tab / Shift Tab", "切换状态页"}, {"鼠标", "点击状态、Provider，滚轮滚动"}, {"← →", "翻页"}, {"↑ ↓", "逐行滚动"}, {"pgup pgdn", "翻页"}, {"home end", "到顶 / 到底"}, {"/", "筛选账号、套餐、状态"},
		{"enter", "保留筛选并退出输入"}, {"esc", "清空筛选，或退出"}, {"ctrl u", "清空筛选词"}, {"r", "立即刷新"},
		{"?", "打开 / 关闭本页"}, {"q", "退出"},
	}
	if back {
		for i := range keys {
			switch keys[i].key {
			case "esc":
				keys[i].label = "清空筛选，或返回 Server"
			case "q":
				keys[i].label = "返回 Server"
			}
		}
	}
	lines := make([]string, 0, len(keys)+3)
	for _, k := range keys {
		lines = append(lines, ofPad(ofInk(p, k.key, ofText), 18)+ofDimText(p, k.label))
	}
	note := "首帧只读本地账号索引，凭据与额度在后台补算。"
	if remote {
		note = "只读 Server 快照；r 重读缓存，不触发上游刷新。"
	}
	lines = append(lines, "", ofDimText(p, note))
	return ofCard(p, "键位", lines, width, ofTonePink)
}

// buildLSFrame 生成整屏行（总行数 <= height，绝不折行），返回可见行、收敛后的 offset 与主列可滚动行数。
func buildLSFrame(m *lsScreenModel, width int, height int, now time.Time) ([]string, int, int) {
	if height < 1 {
		height = 1
	}
	if width < 24 || height < 8 {
		lines := make([]string, height)
		lines[0] = lsTruncate("终端窗口过小，请放大窗口", maxInt(1, width-2))
		m.scrollStart, m.scrollEnd, m.scrollTotal, m.pageSize = 0, 0, 0, 1
		return lines, 0, 1
	}
	p := newPickerPalette()
	s := newOFScreen(p, width)
	m.hits = nil
	groups := m.filteredGroups()
	ok, active, throttled, errs, disabled, total := lsCountSummary(m)

	stats := []ofStat{{dot: ofGood, words: fmt.Sprintf("%d 可用", ok)}}
	if active > 0 {
		stats = append(stats, ofStat{dot: ofPink, words: fmt.Sprintf("%d 请求中", active)})
	}
	if throttled > 0 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 限流", throttled), hot: true})
	}
	if errs > 0 {
		stats = append(stats, ofStat{dot: ofBad, words: fmt.Sprintf("%d 需处理", errs), hot: true})
	}
	origin := "本机 · 只读"
	if m.data.Source != nil {
		origin = "Server · " + m.data.Source.Name + " · 只读"
	}
	if m.loadFailed {
		if m.data.Source != nil {
			origin = "离线 · " + m.data.Source.Name + " · 缓存"
		} else {
			origin = "读取失败 · 本机 · 缓存"
		}
	} else if len(m.data.Warnings) > 0 {
		if m.data.Source != nil {
			origin = "状态未同步 · " + m.data.Source.Name
		} else {
			origin = "状态未同步 · 本机"
		}
	}
	breadcrumb := ofDimText(p, ofCut(origin, s.avail))
	if m.returnToServers {
		back := ofInk(p, "‹ Server", ofPink)
		breadcrumb = back + "  " + ofDimText(p, ofCut(strings.TrimPrefix(origin, "Server · "), maxInt(1, s.avail-ofSize(back)-2)))
		m.hits = append(m.hits, lsHit{x: 3, y: 2, width: ofSize(back), action: "back-servers"})
	}
	top := []string{s.row(ofTopBar(p, s.avail, "账号", stats)), s.row(breadcrumb)}

	inner := s.main - 4
	layout := resolveLSView(inner)

	// 页头：标题 + 最紧张账号提示 / 副标题 / 筛选 / 列头。
	pill := ""
	var tightest *lsAccount
	var tightestPct float64
	for _, a := range lsBaseAccounts(m.data) {
		if a.APIKeyMode || !a.Configured || !a.Account.Enabled || a.RuntimeBlocked {
			continue
		}
		w := lsWindowsOf(a)
		for _, v := range []*float64{w.short, w.long} {
			if v != nil && *v <= 20 && (tightest == nil || *v < tightestPct) {
				tightest, tightestPct = a, *v
			}
		}
	}
	switch {
	case tightest != nil:
		pill = ofPill(p, fmt.Sprintf("! %s #%d 只剩 %d%%", ofBrandOf(tightest.Account.Provider).name, tightest.Account.CLIAccountID, truncateLSPercent(tightestPct)), ofWarn)
	case errs > 0:
		pill = ofPill(p, fmt.Sprintf("! %d 个账号需要处理", errs), ofWarn)
	case ok > 0:
		pill = ofPill(p, fmt.Sprintf("%d 个可用", ok), ofGood)
	}
	sub := fmt.Sprintf("%d 个账号 · %d 个 Provider", total, len(groups))
	if disabled > 0 {
		sub += fmt.Sprintf(" · %d 停用", disabled)
	}
	if m.syncing {
		sub += " · " + ofSpinner(p, m.animFrame) + " 同步中"
	} else if !m.loadedAt.IsZero() {
		sub += " · 同步 " + m.loadedAt.Format("15:04:05")
	}
	third := m.tabsLine(p, s.main, 3+s.side+func() int {
		if s.side > 0 {
			return 2
		}
		return 0
	}(), 5)
	switch {
	case m.editing:
		query := truncateInputTail(m.query, maxInt(4, s.main-30))
		third = ofEnds(ofInk(p, "❯", ofPink)+" "+query+ofInk(p, "▏", ofPink), ofDimText(p, "enter 保留  esc 清空"), s.main)
	case strings.TrimSpace(m.query) != "":
		third = ofDimText(p, "筛选 ") + ofInk(p, "❯", ofPink) + " " + ofBold(p, lsCleanLine(m.query))
	}
	columns := ""
	if layout.meters > 0 && !m.help {
		lead := strings.Repeat(" ", 2+2+6+layout.identity+layout.plan)
		if layout.meters == 2 {
			columns = lead + ofPad(ofDimText(p, "5 小时"), layout.meter+6) + ofDimText(p, "周期")
		} else {
			columns = lead + ofDimText(p, "最紧窗口")
		}
	}
	head := []string{ofEnds(ofBold(p, "账号"), pill, s.main), ofDimText(p, sub), third, columns}

	// 主体：每个 Provider 一张卡片。
	body := make([]string, 0, 64)
	if m.help {
		body = append(body, lsViewHelp(p, s.main, m.returnToServers, m.data.Source != nil)...)
	} else if len(groups) == 0 {
		msg := "当前范围暂无账号"
		if strings.TrimSpace(m.query) != "" {
			msg = "没有匹配「" + truncateDisplay(m.query, 28) + "」的账号，esc 清空筛选"
		}
		body = append(body, ofCard(p, "", []string{ofDimText(p, msg)}, s.main, ofToneDim)...)
	}
	baseByProvider := make(map[string]int)
	for _, a := range lsBaseAccounts(m.data) {
		baseByProvider[a.Account.Provider]++
	}
	for gi, group := range groups {
		if m.help {
			break
		}
		if gi > 0 {
			body = append(body, "")
		}
		tone := ofToneDim
		lines := make([]string, 0, len(group.accounts))
		for _, a := range group.accounts {
			activity := lsAccountActivity(a, m.activities)
			if b := lsStatusBucket(a, activity); b == "error" {
				tone = ofToneWarn
			}
			lines = append(lines, lsViewRow(p, layout, a, activity, lsRotationFor(a, m.rotationStart, now), m.animFrame, inner))
			lines = append(lines, lsResetRows(p, a, inner, now)...)
		}
		if len(lines) == 0 {
			lines = append(lines, ofDimText(p, "该分组暂无可见账号"))
		}
		count := fmt.Sprintf(", %d", len(group.accounts))
		if strings.TrimSpace(m.query) != "" {
			count = fmt.Sprintf(", %d / %d", len(group.accounts), baseByProvider[group.provider])
		}
		title := ofNamed(p, group.provider, "", true) + ofDimText(p, count)
		body = append(body, ofCard(p, title, lines, s.main, tone)...)
	}

	keys := []ofKey{{"Tab", "状态"}, {"↑↓", "滚动"}, {"←→", "翻页"}, {"/", "筛选"}, {"r", "刷新"}, {"?", "键位"}, {"q", "退出"}}
	switch {
	case m.help:
		keys = []ofKey{{"esc", "返回"}, {"?", "关闭"}, {"q", "退出"}}
	case m.editing:
		keys = []ofKey{{"enter", "保留筛选"}, {"ctrl u", "清空"}, {"esc", "清空并退出"}}
	}
	if m.returnToServers && !m.editing {
		keys[len(keys)-1] = ofKey{"q / Esc", "返回 Server"}
	}

	mid := height - len(top) - 2
	room := maxInt(1, mid-len(head))
	window, offset := ofWindow(body, room, m.offset, -1, -1)
	m.scrollStart, m.scrollEnd, m.scrollTotal, m.pageSize = offset, offset+len(window), len(body), room
	right := now.Format("15:04")
	if len(body) > room {
		right = lsPageLabel(offset, room, len(body))
		x := 3 + s.avail - ofSize(right)
		m.hits = append(m.hits, lsHit{x: x, y: height, width: 2, action: "prev-page"}, lsHit{x: x + ofSize(right) - 2, y: height, width: 2, action: "next-page"})
	}
	foot := []string{s.row(""), s.row(ofFoot(p, keys, right, s.avail))}

	s.sideLines = lsSideLines(p, m, collectLSGroups(m.data, ""), s.side, ok, active, throttled, errs, disabled)
	mainLines := append(append([]string(nil), head...), window...)
	out := append(append([]string(nil), top...), s.compose(mainLines, mid, ofBrandSignature(p, ""))...)
	out = append(out, foot...)
	if len(out) > height {
		out = out[:height]
	}
	return out, offset, room
}

func lsSideLines(p pickerPalette, m *lsScreenModel, groups []lsGroup, width int, ok, active, throttled, errs, disabled int) []string {
	if width <= 0 {
		return nil
	}
	lines := []string{ofHeading(p, "PROVIDER", "可用", width, false)}
	for i, g := range groups {
		if i >= 12 {
			lines = append(lines, ofDimText(p, fmt.Sprintf("   还有 %d 家", len(groups)-12)))
			break
		}
		avail := 0
		for _, a := range g.accounts {
			if b := lsStatusBucket(a, lsAccountActivity(a, m.activities)); b == "ok" || b == "active" {
				avail++
			}
		}
		count := fmt.Sprintf("%d/%d", avail, len(g.accounts))
		styled := ofInk(p, count, ofGood)
		switch {
		case avail == 0:
			styled = ofDimText(p, count)
		case avail < len(g.accounts):
			styled = ofInk(p, count, ofWarn)
		}
		name := " " + ofNamed(p, g.provider, "", false)
		if m.provider == g.provider {
			name = ofPill(p, ofBrandOf(g.provider).name, ofPink)
		}
		m.hits = append(m.hits, lsHit{x: 3, y: 3 + len(lines), width: width, provider: g.provider, action: "provider"})
		lines = append(lines, ofEnds(name, styled, width))
	}
	lines = append(lines, "", ofHeading(p, "状态", "", width, false))
	activeSign := ofInk(p, "◈", ofPink)
	if active > 0 {
		activeSign = ofSpinner(p, m.animFrame)
	}
	for index, it := range []struct {
		sign, label string
		n           int
	}{
		{ofInk(p, "●", ofGood), "可用", ok},
		{activeSign, "请求中", active},
		{ofInk(p, "◐", ofWarn), "限流", throttled},
		{ofInk(p, "✕", ofBad), "需处理", errs},
		{ofDimText(p, "○"), "停用", disabled},
	} {
		if m.data.Source != nil && it.label == "请求中" {
			continue
		}
		n := ofDimText(p, fmt.Sprint(it.n))
		if it.n > 0 {
			n = ofBold(p, fmt.Sprint(it.n))
		}
		label := " " + it.sign + " " + it.label
		if m.tab == index+1 {
			label = ofPill(p, it.label, ofPink)
		}
		m.hits = append(m.hits, lsHit{x: 3, y: 3 + len(lines), width: width, tab: index + 1, action: "tab"})
		lines = append(lines, ofEnds(label, n, width))
	}
	return lines
}

package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ls_screen.go：aih ls / aih <provider> ls 的 TTY 面板视图。
// 视觉语法与 aih ss 对齐：自适应底色调色板、圆角外框、状态胶囊坞、fieldset 分组框、
// 列对齐单行行、键帽底栏、Braille 活动指示；只借鉴视觉/交互/动效，不引入外部业务工作流。
// 行高严格 1 行 = 1 个屏幕行（绝不折行），保证逐行增量 diff 不错位。

var (
	lsToneOK     = [3]int{34, 197, 94}
	lsToneSky    = [3]int{56, 189, 248}
	lsToneAmber  = [3]int{245, 158, 11}
	lsToneRose   = [3]int{244, 63, 94}
	lsToneViolet = [3]int{129, 140, 248}
	lsToneMuted  = [3]int{148, 163, 184}
)

type lsScreenModel struct {
	data          *lsData
	activities    map[string]lsActivity
	query         string
	editing       bool
	help          bool
	offset        int
	scrollStart   int
	scrollEnd     int
	scrollTotal   int
	pageSize      int
	animFrame     int
	rotationStart time.Time
	loadedAt      time.Time
	syncing       bool
}

type lsGroup struct {
	provider string
	accounts []*lsAccount
}

// lsTruncate 截断带 SGR 字符串到 width 列，末尾省略号不重置行底色。
func lsTruncate(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(stripANSI(text)) <= width {
		return text
	}
	var b strings.Builder
	used := 0
	for index := 0; index < len(text); {
		if text[index] == 0x1b && index+1 < len(text) && text[index+1] == '[' {
			end := index + 2
			for end < len(text) && !(text[end] >= 'A' && text[end] <= 'Z') && !(text[end] >= 'a' && text[end] <= 'z') {
				end++
			}
			if end < len(text) {
				end++
			}
			b.WriteString(text[index:end])
			index = end
			continue
		}
		r, size := utf8.DecodeRuneInString(text[index:])
		if size <= 0 {
			size = 1
		}
		next := displayRuneWidth(r)
		if used+next > width-1 {
			break
		}
		b.WriteString(text[index : index+size])
		used += next
		index += size
	}
	b.WriteString("…\x1b[22;39m")
	return b.String()
}

func lsCleanLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func lsCell(text string, width int) string {
	if width <= 0 {
		return ""
	}
	t := lsTruncate(text, width)
	return t + strings.Repeat(" ", maxInt(0, width-displayWidth(stripANSI(t))))
}

func lsFgHeading(p pickerPalette) string { return p.fgPrefix([3]int{232, 238, 248}, 255, 37) }
func lsFgOK(p pickerPalette) string      { return p.fgPrefix([3]int{74, 222, 128}, 78, 32) }
func lsFgAmber(p pickerPalette) string   { return p.fgPrefix([3]int{251, 191, 36}, 214, 33) }
func lsFgRose(p pickerPalette) string    { return p.fgPrefix([3]int{251, 113, 133}, 203, 31) }
func lsFgSky(p pickerPalette) string     { return p.fgPrefix([3]int{125, 211, 252}, 117, 36) }
func lsFgViolet(p pickerPalette) string  { return p.fgPrefix([3]int{167, 139, 250}, 147, 35) }
func lsFgAccent(p pickerPalette) string  { return p.fgPrefix([3]int{110, 225, 255}, 51, 36) }

// lsChip 对称胶囊徽章：浅底为 pastel 浅彩底+深字，深底为宝石轻底+亮字。
func lsChip(p pickerPalette, text, fgSGR string, tone [3]int, bgSGR string) string {
	if text == "" {
		return ""
	}
	if p.depth == depth256 || p.depth == depthTruecolor {
		bg := p.pillTintBG(tone)
		return bg + " " + fgSGR + text + " " + p.restoreLineBG(bgSGR)
	}
	return p.seg(text, fgSGR, false)
}

type lsChipSpec struct {
	label string
	fg    string
	tone  [3]int
}

// lsPackChips 按胶囊完整宽度贪心装填（每个胶囊含左右各 1 空格，胶囊间 2 空格），不切断半个胶囊。
func lsCountChip(p pickerPalette, icon, label string, count int, fgSGR string, tone [3]int) string {
	text := icon + " " + label + " " + fmt.Sprint(count)
	if count <= 0 {
		return p.dim(text)
	}
	return lsChip(p, text, fgSGR, tone, "")
}

func lsPackChips(p pickerPalette, specs []lsChipSpec, width int, bgSGR string) string {
	if width <= 0 || len(specs) == 0 {
		return ""
	}
	indices := make([]int, 0, len(specs))
	used := 0
	for i, spec := range specs {
		cw := displayWidth(spec.label) + 2
		need := cw
		if len(indices) > 0 {
			need += 2
		}
		if used+need > width {
			continue
		}
		indices = append(indices, i)
		used += need
	}
	if len(indices) == 0 {
		return ""
	}
	parts := make([]string, 0, len(indices))
	for _, i := range indices {
		spec := specs[i]
		parts = append(parts, lsChip(p, spec.label, spec.fg, spec.tone, bgSGR))
	}
	return strings.Join(parts, "  ")
}

func lsProviderAccent(p pickerPalette, provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "zcode":
		return p.fgPrefix([3]int{56, 189, 248}, 117, 36)
	case "workbuddy", "workbuddycn":
		return p.fgPrefix([3]int{167, 139, 250}, 141, 35)
	case "trae", "traecn":
		return p.fgPrefix([3]int{45, 212, 191}, 80, 36)
	default:
		return p.providerColor(provider)
	}
}

func lsAccountActivity(a *lsAccount, activities map[string]lsActivity) lsActivity {
	if a == nil || activities == nil {
		return lsActivity{}
	}
	return activities[a.Account.Provider+":"+a.Account.AccountRef]
}

func lsAccountSearchText(a *lsAccount) string {
	parts := []string{
		a.Account.Provider,
		fmt.Sprint(a.Account.CLIAccountID),
		a.Account.DisplayName,
		a.Account.Email,
		a.PlanLabel,
		a.UsageLabel,
		a.BaseURL,
		"Account ID: " + fmt.Sprint(a.Account.CLIAccountID),
	}
	parts = append(parts, a.IdentityVariants...)
	parts = append(parts, a.Throttle...)
	if a.Account.IsDefault {
		parts = append(parts, "默认", "default")
	}
	if a.IsMobile {
		parts = append(parts, "手机", "mobile")
	}
	if !a.Account.Enabled {
		parts = append(parts, "关闭", "停用", "disabled")
	}
	if !a.Configured {
		parts = append(parts, "待登录")
	}
	if a.RuntimeBlocked {
		parts = append(parts, "认证失效", "不可用", "限流")
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func lsBaseAccounts(data *lsData) []*lsAccount {
	if data == nil {
		return nil
	}
	out := make([]*lsAccount, 0, len(data.Accounts))
	for _, a := range data.Accounts {
		if a == nil || a.Hidden || a.Folded {
			continue
		}
		out = append(out, a)
	}
	return out
}

func collectLSGroups(data *lsData, query string) []lsGroup {
	if data == nil {
		return nil
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	counts := data.ProviderCounts
	if counts == nil {
		counts = make(map[string]int)
		for _, a := range lsBaseAccounts(data) {
			counts[a.Account.Provider]++
		}
	}
	providerIDs := lsProviderIDsWithCounts(data.ProviderOrder, counts, data.ProviderScope)
	byProvider := make(map[string][]*lsAccount)
	for _, a := range lsBaseAccounts(data) {
		byProvider[a.Account.Provider] = append(byProvider[a.Account.Provider], a)
	}
	groups := make([]lsGroup, 0, len(providerIDs))
	for _, provider := range providerIDs {
		group := byProvider[provider]
		kept := make([]*lsAccount, 0, len(group))
		for _, a := range group {
			if needle != "" && !strings.Contains(lsAccountSearchText(a), needle) {
				continue
			}
			kept = append(kept, a)
		}
		if len(kept) == 0 && needle != "" {
			continue
		}
		groups = append(groups, lsGroup{provider: provider, accounts: kept})
	}
	return groups
}

type lsColumnLayout struct {
	status   int
	id       int
	plan     int
	identity int
	badges   int
	quota    int
}

func (l lsColumnLayout) widths() []int {
	ws := []int{l.status, l.id}
	if l.plan > 0 {
		ws = append(ws, l.plan)
	}
	ws = append(ws, l.identity)
	if l.badges > 0 {
		ws = append(ws, l.badges)
	}
	if l.quota > 0 {
		ws = append(ws, l.quota)
	}
	return ws
}

func resolveLSLayout(width int) lsColumnLayout {
	type tier struct {
		id, plan, badges, quota, minID int
	}
	tiers := []tier{
		{6, 10, 18, 42, 24},
		{6, 9, 16, 36, 20},
		{6, 9, 14, 30, 16},
		{6, 9, 12, 24, 14},
		{6, 9, 0, 22, 12},
		{6, 0, 0, 18, 10},
		{5, 0, 0, 0, 4},
	}
	gap := 2
	for _, t := range tiers {
		cols := 3 // status + id + identity
		if t.plan > 0 {
			cols++
		}
		if t.badges > 0 {
			cols++
		}
		if t.quota > 0 {
			cols++
		}
		identity := width - (2 + t.id + t.plan + t.badges + t.quota) - gap*(cols-1)
		if identity >= t.minID {
			return lsColumnLayout{status: 2, id: t.id, plan: t.plan, identity: identity, badges: t.badges, quota: t.quota}
		}
	}
	idW := 5
	identity := width - 2 - idW - 2*gap
	if identity < 1 {
		identity = 1
	}
	return lsColumnLayout{status: 2, id: idW, identity: identity}
}

func lsRenderCells(cells []string, widths []int) string {
	parts := make([]string, 0, len(widths))
	for i, w := range widths {
		cell := ""
		if i < len(cells) {
			cell = cells[i]
		}
		parts = append(parts, lsCell(cell, w))
	}
	return strings.Join(parts, "  ")
}

func lsHeaderRow(p pickerPalette, layout lsColumnLayout) string {
	cells := []string{"", "ID"}
	if layout.plan > 0 {
		cells = append(cells, "套餐")
	}
	cells = append(cells, "账号身份")
	if layout.badges > 0 {
		cells = append(cells, "标记")
	}
	if layout.quota > 0 {
		cells = append(cells, "剩余额度")
	}
	fg := p.fgPrefix([3]int{160, 210, 235}, 117, 36)
	styled := make([]string, 0, len(cells))
	for _, label := range cells {
		styled = append(styled, p.seg(label, fg, true))
	}
	return lsRenderCells(styled, layout.widths())
}

func lsTopBorder(geo pickerFrameGeometry, m *lsScreenModel, groups []lsGroup) string {
	p := geo.pal
	titleStyled := cliGradientText(p, "◈ aih ls", cliPrismCyan, cliPrismViolet, true) +
		p.seg(" · 账号指挥舱", p.fgPrefix([3]int{150, 165, 185}, 247, 37), false)
	total := len(lsBaseAccounts(m.data))
	metaPlain := fmt.Sprintf("● LIVE · %d 账号 · %d 组", total, len(groups))
	metaStyled := p.seg("● ", lsFgOK(p), false) + p.dim(fmt.Sprintf("LIVE · %d 账号 · %d 组", total, len(groups)))
	if m.syncing {
		metaPlain = fmt.Sprintf("↻ SYNC · %d 账号", total)
		metaStyled = p.seg("↻ ", lsFgSky(p), false) + p.dim(fmt.Sprintf("SYNC · %d 账号", total))
	}
	if geo.bodyWidth < 56 {
		metaStyled = ""
	}
	_ = metaPlain
	return cliPrismRule(p, geo.bodyWidth+4, "╭", "╮", titleStyled, metaStyled, cliPrismTop)
}

func lsCountSummary(m *lsScreenModel) (ok, active, throttled, errs, disabled, total int) {
	base := lsBaseAccounts(m.data)
	total = len(base)
	for _, a := range base {
		switch lsStatusBucket(a, lsAccountActivity(a, m.activities)) {
		case "error":
			errs++
		case "throttled":
			throttled++
		case "disabled":
			disabled++
		case "active":
			active++
		default:
			ok++
		}
	}
	return ok, active, throttled, errs, disabled, total
}

func lsMetricDeckRows(geo pickerFrameGeometry, m *lsScreenModel) []string {
	ok, active, throttled, errs, disabled, total := lsCountSummary(m)
	healthyPct := 0
	if total > 0 {
		healthyPct = (ok * 100) / total
	}
	okTone := cliToneOK
	if total > 0 && ok == 0 {
		okTone = cliToneErr
	}
	activeIcon := "◈"
	if active > 0 {
		activeIcon = lsBrailleFrames[m.animFrame%len(lsBrailleFrames)]
	}
	throttleTone := cliToneNeutral
	if throttled > 0 {
		throttleTone = cliToneWarn
	}
	errTone := cliToneViolet
	if errs > 0 {
		errTone = cliToneErr
	}
	cards := []cliMetricCard{
		{Icon: "●", Label: "可用", Value: fmt.Sprintf("%d/%d", ok, total), Unit: fmt.Sprintf("%d%%", healthyPct), Tone: okTone},
		{Icon: activeIcon, Label: "请求中", Value: fmt.Sprint(active), Unit: "in-flight", Tone: cliToneAccent},
		{Icon: "◐", Label: "限流", Value: fmt.Sprint(throttled), Unit: "cooldown", Tone: throttleTone},
		{Icon: "✕", Label: "异常", Value: fmt.Sprint(errs), Unit: fmt.Sprintf("停用 %d", disabled), Tone: errTone},
	}
	rawLines := renderMetricDeckLines(geo.pal, geo.bodyWidth, cards)
	wrapped := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		wrapped = append(wrapped, geo.wrap(line, ""))
	}
	return wrapped
}

// lsStatusBucket 互斥归类：异常 > 限流 > 停用 > 请求中 > 可用，保证胶囊计数相加等于账号数。
func lsStatusBucket(a *lsAccount, activity lsActivity) string {
	if a.RuntimeBlocked || a.QuotaStatus == "exhausted" {
		return "error"
	}
	if len(a.Throttle) > 0 {
		return "throttled"
	}
	if !a.Account.Enabled || !a.Configured {
		return "disabled"
	}
	if activity.InFlight > 0 {
		return "active"
	}
	return "ok"
}

func lsAttentionLine(geo pickerFrameGeometry, m *lsScreenModel, groups []lsGroup) string {
	p := geo.pal
	base := lsBaseAccounts(m.data)
	var ok, active, throttled, errs, disabled int
	for _, a := range base {
		switch lsStatusBucket(a, lsAccountActivity(a, m.activities)) {
		case "error":
			errs++
		case "throttled":
			throttled++
		case "disabled":
			disabled++
		case "active":
			active++
		default:
			ok++
		}
	}
	shown := 0
	for _, g := range groups {
		shown += len(g.accounts)
	}
	leftPlain := fmt.Sprintf("账号池（%d）", len(base))
	if strings.TrimSpace(m.query) != "" {
		leftPlain = fmt.Sprintf("筛选（%d/%d）", shown, len(base))
	}
	spinIcon := "↻"
	if active > 0 {
		spinIcon = lsBrailleFrames[m.animFrame%len(lsBrailleFrames)]
	}
	left := p.seg(leftPlain, lsFgHeading(p), true) + "  " +
		lsCountChip(p, "●", "可用", ok, lsFgOK(p), lsToneOK) + "  " +
		lsCountChip(p, spinIcon, "请求中", active, lsFgSky(p), lsToneSky) + "  " +
		lsCountChip(p, "◐", "限流", throttled, lsFgAmber(p), lsToneAmber) + "  " +
		lsCountChip(p, "✕", "异常", errs, lsFgRose(p), lsToneRose)
	if disabled > 0 {
		left += "  " + lsCountChip(p, "○", "停用", disabled, p.fgPrefix([3]int{148, 163, 184}, 250, 37), lsToneMuted)
	}

	rightText := fmt.Sprintf("%d 个分组", len(groups))
	if strings.TrimSpace(m.query) != "" {
		rightText = fmt.Sprintf("命中 %d 组", len(groups))
	}
	if m.help {
		rightText = "快捷键速查"
	}
	return geo.wrap(joinLeftRight(left, p.dim(rightText), geo.bodyWidth), "")
}

func lsActionLine(geo pickerFrameGeometry, m *lsScreenModel, showPoolPrefix bool) string {
	p := geo.pal
	if m.help {
		items := []struct{ k, label string }{{"Esc", "返回列表"}, {"?", "关闭速查"}, {"q", "退出"}}
		parts := make([]string, 0, len(items))
		for _, it := range items {
			parts = append(parts, p.keycapTone(it.k, lsFgAccent(p), lsToneSky, "")+" "+p.seg(it.label, p.fgPrefix([3]int{198, 208, 222}, 250, 37), false))
		}
		return geo.wrap(joinLeftRight(strings.Join(parts, "  "), p.dim("账号池实时面板"), geo.bodyWidth), "")
	}
	if m.editing {
		inputWidth := maxInt(4, geo.bodyWidth-50)
		visibleQuery := truncateInputTail(m.query, inputWidth)
		inputPart := p.seg("❯ "+visibleQuery, p.fgPrefix([3]int{110, 235, 255}, 51, 96), true) +
			p.seg("▏", p.fgPrefix([3]int{110, 235, 255}, 51, 96), false)
		hint := p.dim("  Enter 保留筛选 · Esc 清空 · Ctrl+U 清空")
		return geo.wrap(inputPart+hint, p.accentTintBG())
	}
	if strings.TrimSpace(m.query) != "" {
		left := p.dim("筛选 ") + p.seg("❯ ", lsFgAccent(p), true) + p.seg(lsCleanLine(m.query), lsFgHeading(p), true)
		right := p.dim(" / 继续筛选 · Esc 清空")
		return geo.wrap(joinLeftRight(left, right, geo.bodyWidth), "")
	}
	scopeText := "全部 Provider"
	if m.data != nil && len(m.data.ProviderScope) > 0 {
		names := lsScopeNames(m.data.ProviderScope, m.data.ProviderScopeOrder)
		scopeText = strings.Join(names, " · ")
	}
	left := ""
	if showPoolPrefix {
		total := len(lsBaseAccounts(m.data))
		left = p.seg(fmt.Sprintf("账号池（%d）", total), lsFgHeading(p), true) + p.dim(" · ")
	}
	left += p.dim("范围 ") + p.seg("❯ ", lsFgAccent(p), true) + p.seg(lsCleanLine(scopeText), lsFgHeading(p), true)
	statusText := "本机实时快照"
	if m.syncing {
		statusText = "额度同步中…"
	} else if !m.loadedAt.IsZero() {
		statusText = "同步 " + m.loadedAt.Format("15:04:05")
	}
	right := p.dim(statusText)
	if m.scrollTotal > m.pageSize && m.pageSize > 0 {
		right = p.dim(fmt.Sprintf("行 %d-%d/%d · ", m.scrollStart+1, m.scrollEnd, m.scrollTotal)) + right
	}
	return geo.wrap(joinLeftRight(left, right, geo.bodyWidth), "")
}

func lsPlanCell(p pickerPalette, a *lsAccount, bgSGR string) string {
	if a.PlanLabel != "" {
		return lsChip(p, lsCleanLine(a.PlanLabel), lsFgViolet(p), lsToneViolet, bgSGR)
	}
	if a.APIKeyMode {
		return lsChip(p, "API", p.fgPrefix([3]int{148, 163, 184}, 250, 37), lsToneMuted, bgSGR)
	}
	return ""
}

func lsIdentityCell(p pickerPalette, a *lsAccount, rotation int) string {
	var primary, secondary string
	if a.APIKeyMode {
		name := meaningfulLSName(a.Account.DisplayName, a.Account.Provider)
		host := lsHost(a.BaseURL)
		switch {
		case name != "" && host != "":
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
		if primary == "" {
			primary = a.Account.Email
		}
		if primary == "" {
			primary = a.Account.DisplayName
		}
		if primary == "" {
			primary = "未识别身份"
		}
		name := meaningfulLSName(a.Account.DisplayName, a.Account.Provider)
		if name != "" && !strings.Contains(primary, name) {
			secondary = name
		}
	}
	text := p.seg(lsCleanLine(primary), lsFgHeading(p), true)
	if secondary != "" {
		text += p.seg("  "+lsCleanLine(secondary), p.fgPrefix([3]int{148, 163, 184}, 250, 37), false)
	}
	if len(a.ClientBindings) > 0 {
		labels := make([]string, 0, len(a.ClientBindings))
		for _, b := range a.ClientBindings {
			labels = append(labels, fmt.Sprintf("%s#%d", b.Provider, b.CLIAccountID))
		}
		text += p.dim(" 绑定:" + strings.Join(labels, ","))
	}
	return text
}

func lsShortThrottle(badge string) string {
	raw := strings.TrimSpace(strings.Trim(badge, "[]"))
	idx := strings.LastIndex(raw, " ")
	if idx < 0 || idx+1 >= len(raw) {
		return raw
	}
	clock := raw[idx+1:]
	return "限流 " + clock
}

func lsBadgesCell(p pickerPalette, a *lsAccount, rotation int, tty bool, width int, bgSGR string) string {
	specs := make([]lsChipSpec, 0, 5)
	if a.Account.IsDefault {
		specs = append(specs, lsChipSpec{label: "默认", fg: lsFgSky(p), tone: lsToneSky})
	}
	if a.IsMobile {
		specs = append(specs, lsChipSpec{label: "手机", fg: lsFgSky(p), tone: lsToneSky})
	}
	if !a.Account.Enabled {
		specs = append(specs, lsChipSpec{label: "已停用", fg: p.fgPrefix([3]int{148, 163, 184}, 250, 37), tone: lsToneMuted})
	}
	if a.RuntimeBlocked {
		label := "运行态不可用"
		if a.Runtime.normalized() == "auth_invalid" {
			label = "认证失效"
		}
		specs = append(specs, lsChipSpec{label: label, fg: lsFgRose(p), tone: lsToneRose})
	}
	if !a.Configured {
		specs = append(specs, lsChipSpec{label: "待登录", fg: lsFgAmber(p), tone: lsToneAmber})
	}
	if !a.RuntimeBlocked && a.QuotaStatus == "exhausted" {
		specs = append(specs, lsChipSpec{label: "额度耗尽", fg: lsFgRose(p), tone: lsToneRose})
	}
	if len(a.Throttle) > 0 {
		if tty && len(a.Throttle) > 1 {
			specs = append(specs, lsChipSpec{label: lsShortThrottle(a.Throttle[rotation%len(a.Throttle)]), fg: lsFgAmber(p), tone: lsToneAmber})
		} else {
			specs = append(specs, lsChipSpec{label: lsShortThrottle(a.Throttle[0]), fg: lsFgAmber(p), tone: lsToneAmber})
		}
	}
	if a.DuplicateOf > 0 {
		specs = append(specs, lsChipSpec{label: fmt.Sprintf("重复 #%d", a.DuplicateOf), fg: lsFgRose(p), tone: lsToneRose})
	}
	return lsPackChips(p, specs, width, bgSGR)
}

func lsFirstPercentIn(text string) (int, bool) {
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			continue
		}
		j := i
		for j < len(text) && text[j] >= '0' && text[j] <= '9' {
			j++
		}
		if j < len(text) && text[j] == '%' {
			if n, err := strconv.Atoi(text[i:j]); err == nil && n >= 0 && n <= 100 {
				return n, true
			}
		}
		i = j - 1
	}
	return 0, false
}

func lsMinPercentIn(text string) (int, bool) {
	best := -1
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			continue
		}
		j := i
		for j < len(text) && text[j] >= '0' && text[j] <= '9' {
			j++
		}
		if j < len(text) && text[j] == '%' {
			if n, err := strconv.Atoi(text[i:j]); err == nil && n >= 0 && n <= 100 && (best < 0 || n < best) {
				best = n
			}
		}
		i = j - 1
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

// lsQuotaBar 使用 1/8 块高精度 Truecolor 热力渐变条表示剩余额度，与 aih usage / aih doctor 视觉完全统一。
func lsQuotaBar(p pickerPalette, pct int, cells int) string {
	return cliThermalBar(p, float64(pct), cells, "█", "·")
}

func lsQuotaCell(p pickerPalette, a *lsAccount, rotation int, tty bool, width int, bgSGR string) string {
	if width <= 0 {
		return ""
	}
	if a.APIKeyMode {
		return p.dim("API Key 模式") + p.restoreLineBG(bgSGR)
	}
	if !a.Configured {
		return p.dim("登录后查询额度") + p.restoreLineBG(bgSGR)
	}
	label := strings.TrimSpace(a.UsageLabel)
	if label == "" && len(a.UsageVariants) > 0 {
		if tty {
			label = a.UsageVariants[rotation%len(a.UsageVariants)]
		} else {
			label = a.UsageVariants[0]
		}
	}
	if label == "" && a.RemainingPct != nil {
		label = formatLSPercent(*a.RemainingPct)
	}
	pct, ok := lsFirstPercentIn(label)
	if !ok && a.RemainingPct != nil {
		pct = truncateLSPercent(*a.RemainingPct)
		ok = true
	}
	label = strings.ReplaceAll(label, "7days", "7d")
	label = strings.ReplaceAll(label, "30days", "30d")
	label = strings.ReplaceAll(label, " / ", " · ")
	label = strings.ReplaceAll(label, ", ", " · ")
	label = strings.ReplaceAll(label, "[", "")
	label = strings.ReplaceAll(label, "]", "")

	fg := lsFgSky(p)
	switch {
	case a.QuotaStatus == "exhausted" || (ok && pct <= 12):
		fg = lsFgRose(p)
	case ok && pct <= 30:
		fg = lsFgAmber(p)
	case ok:
		fg = lsFgOK(p)
	}
	if label == "" {
		return p.dim("额度未知") + p.restoreLineBG(bgSGR)
	}
	if width >= 16 && ok {
		cells := 5
		if width >= 22 {
			cells = 8
		}
		return lsQuotaBar(p, pct, cells) + p.seg(" ", fg, false) + p.seg(lsCleanLine(label), fg, false) + p.restoreLineBG(bgSGR)
	}
	return p.seg(lsCleanLine(label), fg, false) + p.restoreLineBG(bgSGR)
}

func lsAccountLine(p pickerPalette, layout lsColumnLayout, a *lsAccount, activity lsActivity, rotation int, tty bool, frame int) string {
	var marker string
	if activity.InFlight > 0 {
		marker = p.seg(lsBrailleFrames[frame%len(lsBrailleFrames)], lsFgOK(p), true)
	} else {
		switch lsStatusBucket(a, activity) {
		case "error":
			marker = p.seg("✕", lsFgRose(p), true)
		case "throttled":
			marker = p.seg("◐", lsFgAmber(p), true)
		case "disabled":
			marker = p.dim("○")
		default:
			marker = p.seg("●", lsFgOK(p), true)
		}
	}
	cells := []string{marker, p.seg("#"+strconv.FormatInt(a.Account.CLIAccountID, 10), lsFgAccent(p), true)}
	if layout.plan > 0 {
		cells = append(cells, lsPlanCell(p, a, ""))
	}
	cells = append(cells, lsIdentityCell(p, a, rotation))
	if layout.badges > 0 {
		cells = append(cells, lsBadgesCell(p, a, rotation, tty, layout.badges, ""))
	}
	if layout.quota > 0 {
		cells = append(cells, lsQuotaCell(p, a, rotation, tty, layout.quota, ""))
	}
	return lsRenderCells(cells, layout.widths())
}

func lsHelpLines(geo pickerFrameGeometry) []string {
	p := geo.pal
	groups := [][]pickerKeyLabel{
		{
			{key: "↑↓", label: "上下滚动一行"},
			{key: "PgUp/PgDn", label: "翻页滚动"},
			{key: "Home/End", label: "到顶部 / 底部"},
			{key: "r", label: "立即刷新数据"},
			{key: "q", label: "退出列表"},
		},
		{
			{key: "/", label: "筛选账号/套餐/状态"},
			{key: "Enter", label: "保留筛选并退出输入"},
			{key: "Esc", label: "清空筛选 / 退出"},
			{key: "Ctrl+U", label: "清空当前筛选词"},
			{key: "?", label: "显示/关闭本速查"},
		},
	}
	out := []string{
		geo.wrap("  "+p.seg("操作速查", lsFgAccent(p), true), ""),
		geo.wrap("", ""),
	}
	colW := (geo.bodyWidth - 4) / 2
	if colW < 14 {
		colW = geo.bodyWidth
	}
	for i := 0; i < 5; i++ {
		left := "  " + formatHelpItem(groups[0][i], colW, 12, p)
		if geo.bodyWidth >= 76 {
			right := "  " + formatHelpItem(groups[1][i], colW, 12, p)
			// 固定列宽对齐双列，不让右列贴屏幕右缘参差不齐
			line := lsCell(left, geo.bodyWidth/2-1) + right
			out = append(out, geo.wrap(line, ""))
		} else {
			out = append(out, geo.wrap(left, ""))
		}
	}
	if geo.bodyWidth < 76 {
		for i := 0; i < 5; i++ {
			out = append(out, geo.wrap("  "+formatHelpItem(groups[1][i], geo.bodyWidth-2, 12, p), ""))
		}
	}
	out = append(out,
		geo.wrap("", ""),
		geo.wrap("  "+p.dim("首帧只读本地索引，凭据镜像与额度在后台异步补算，不阻塞首屏。"), ""),
		geo.wrap("  "+p.dim("配色随终端真实底色自适应；仅请求中的账号与胶囊显示 Braille 转圈。"), ""),
	)
	return out
}

func lsKeycap(p pickerPalette, key string) string {
	switch key {
	case "/", "r", "Enter":
		return p.keycapTone(key, lsFgAccent(p), lsToneSky, "")
	case "↑↓", "PgUp", "PgDn", "Home/End":
		return p.keycapTone(key, lsFgViolet(p), lsToneViolet, "")
	case "?":
		return p.keycapTone(key, lsFgOK(p), lsToneOK, "")
	case "Esc", "q":
		return p.keycapTone(key, lsFgRose(p), lsToneRose, "")
	default:
		return p.keycap(key, "")
	}
}

func lsActionBarLines(geo pickerFrameGeometry) []string {
	p := geo.pal
	type item struct{ key, label string }
	var rows [2][]item
	cols := 2
	switch {
	case geo.bodyWidth >= 104:
		cols = 5
		rows[0] = []item{{"↑↓", "滚动"}, {"PgUp", "上翻页"}, {"PgDn", "下翻页"}, {"Home/End", "到顶/底"}, {"r", "刷新"}}
		rows[1] = []item{{"/", "过滤搜索"}, {"Enter", "保留筛选"}, {"Esc", "清空/退出"}, {"?", "键位速查"}, {"q", "退出"}}
	case geo.bodyWidth >= 60:
		cols = 3
		rows[0] = []item{{"/", "过滤"}, {"↑↓", "滚动"}, {"r", "刷新"}}
		rows[1] = []item{{"Enter", "保留"}, {"Esc", "清空/退出"}, {"q", "退出"}}
	default:
		rows[0] = []item{{"/", "过滤"}, {"Esc", "退出"}}
		rows[1] = []item{{"↑↓", "滚动"}, {"q", "退出"}}
	}
	out := []string{geo.sepBorder()}
	labelSGR := p.fgPrefix([3]int{206, 216, 230}, 252, 37)
	for r := 0; r < 2; r++ {
		items := rows[r]
		colW := (geo.bodyWidth - 2*(cols-1)) / cols
		if colW < 4 {
			colW = 4
		}
		cells := make([]string, 0, cols)
		for _, it := range items {
			kw := displayWidth(it.key) + 2
			budget := colW - kw - 1
			if budget < 0 {
				budget = 0
			}
			label := truncateDisplay(it.label, budget)
			cell := lsKeycap(p, it.key) + " " + p.seg(label, labelSGR, false)
			used := kw + 1 + displayWidth(label)
			if used < colW {
				cell += strings.Repeat(" ", colW-used)
			}
			cells = append(cells, cell)
		}
		out = append(out, geo.wrap(strings.Join(cells, "  "), ""))
	}
	return out
}

// buildLSFrame 生成钉住顶栏与键帽底栏的整屏行（总行数严格 <= height，绝不折行也不越行）。
// 返回可见行、收敛后的 offset 与窗口行数 pageSize。
func buildLSFrame(m *lsScreenModel, width int, height int, now time.Time) ([]string, int, int) {
	if height < 1 {
		height = 1
	}
	if width < 24 || height < 8 {
		msg := lsTruncate("终端窗口过小，请放大窗口", maxInt(1, width-2))
		lines := make([]string, height)
		for i := range lines {
			lines[i] = ""
		}
		lines[0] = msg
		m.scrollStart, m.scrollEnd, m.scrollTotal = 0, 0, 0
		m.pageSize = 1
		return lines, 0, 1
	}
	geo := newPickerFrameGeometry(width)
	p := geo.pal
	groups := collectLSGroups(m.data, m.query)

	showDeck := geo.bodyWidth >= 76 && height >= 20
	top := []string{lsTopBorder(geo, m, groups)}
	if showDeck {
		top = append(top, lsMetricDeckRows(geo, m)...)
		top = append(top, lsActionLine(geo, m, true))
	} else {
		top = append(top, lsAttentionLine(geo, m, groups))
		top = append(top, lsActionLine(geo, m, false))
	}
	top = append(top, geo.wrap("", ""))
	bottom := append(lsActionBarLines(geo), geo.bottomBorder())
	fixedTop, fixedBottom := len(top), len(bottom)

	body := make([]string, 0)
	if m.help {
		body = append(body, lsHelpLines(geo)...)
	} else {
		subBody := geo.bodyWidth - 6
		if subBody < 12 {
			subBody = 12
		}
		subGeo := pickerFrameGeometry{pal: p, bodyWidth: subBody}
		boxLine := func(boxFull string) string { return geo.wrap(" "+boxFull+" ", "") }
		layout := resolveLSLayout(subBody)
		if len(groups) == 0 {
			msg := "当前范围暂无账号"
			if strings.TrimSpace(m.query) != "" {
				msg = "没有匹配「" + truncateDisplay(m.query, 28) + "」的账号（按 Esc 清空筛选）"
			}
			body = append(body, geo.wrap("", ""), geo.wrap("  "+p.dim(msg), ""), geo.wrap("", ""))
		}
		baseByProvider := make(map[string]int)
		for _, a := range lsBaseAccounts(m.data) {
			baseByProvider[a.Account.Provider]++
		}
		for gi, group := range groups {
			if gi > 0 {
				body = append(body, geo.wrap("", ""))
			}
			provRGB := p.providerRGB(group.provider)
			provTitle := p.seg("◆ ", lsProviderAccent(p, group.provider), true) + p.seg(group.provider, lsProviderAccent(p, group.provider), true)
			countNote := fmt.Sprintf("%d 个", len(group.accounts))
			if strings.TrimSpace(m.query) != "" {
				countNote = fmt.Sprintf("%d / %d", len(group.accounts), baseByProvider[group.provider])
			} else if len(group.accounts) > 0 {
				avail := 0
				for _, a := range group.accounts {
					if lsStatusBucket(a, lsAccountActivity(a, m.activities)) == "ok" || lsStatusBucket(a, lsAccountActivity(a, m.activities)) == "active" {
						avail++
					}
				}
				if avail < len(group.accounts) {
					countNote = fmt.Sprintf("%d/%d 可用", avail, len(group.accounts))
				}
			}
			body = append(body, boxLine(cliAccentRule(p, subBody+4, "╭", "╮", provTitle, p.dim(countNote), provRGB, cliPrismViolet)))
			body = append(body, boxLine(subGeo.wrap(lsHeaderRow(p, layout), p.surfaceBG())))
			if len(group.accounts) == 0 {
				body = append(body, boxLine(subGeo.wrap("  "+p.dim("(Empty) 该分组暂无可见账号"), "")))
			} else {
				for rowIdx, a := range group.accounts {
					rotation := lsRotationFor(a, m.rotationStart, now)
					activity := lsAccountActivity(a, m.activities)
					row := lsAccountLine(p, layout, a, activity, rotation, true, m.animFrame)
					body = append(body, boxLine(subGeo.wrapZebra(rowIdx, row)))
				}
			}
			body = append(body, boxLine(cliAccentBottomRule(p, subBody+4, provRGB, cliPrismViolet)))
		}
	}
	available := height - fixedTop - fixedBottom
	if available < 1 {
		lines := append(append([]string(nil), top...), bottom...)
		if len(lines) > height {
			lines = lines[:height]
		}
		return lines, 0, maxInt(1, height)
	}
	maxOffset := maxInt(0, len(body)-available)
	offset := m.offset
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	end := offset + available
	if end > len(body) {
		end = len(body)
	}
	lines := make([]string, 0, fixedTop+(end-offset)+fixedBottom)
	lines = append(lines, top...)
	lines = append(lines, body[offset:end]...)
	lines = append(lines, bottom...)
	m.scrollStart = offset
	m.scrollEnd = end
	m.scrollTotal = len(body)
	m.pageSize = available
	return lines, offset, available
}

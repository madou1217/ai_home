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
	hasShort                   bool
	outerW                     int
}

// resolveLSViewFor 按当前可见账号的真实内容动态分配列宽（疏密有致、绝不出现无意义的空列与中间大段空白）：
// 1. 若当前全部账号均无 5 小时窗口（如 CodeBuddy / CodeBuddy CN），自动省去空 5h 列，把宽度留给清晰的周期进度条与完整恢复时间；
// 2. 身份列按实际最长身份自适应（[16, 30]），绝不把超宽终端的空白全部塞进身份列造成视觉割裂；
// 3. 超宽屏下卡片外宽收束至自然的宋式版心宽度（外留余白、内无空洞）。
func resolveLSViewFor(accounts []*lsAccount, maxOuter int) lsViewLayout {
	maxInner := maxInt(20, maxOuter-4)
	hasShort := false
	hasPlan := false
	maxIdent := 14
	maxEnd := 10
	for _, a := range accounts {
		w := lsWindowsOf(a)
		if w.short != nil {
			hasShort = true
		}
		if a.PlanLabel != "" || a.APIKeyMode {
			hasPlan = true
		}
		identW := displayWidth(lsPlainIdentity(a))
		if identW > maxIdent {
			maxIdent = identW
		}
		if len(a.Throttle) > 0 {
			if tw := displayWidth(lsShortThrottle(a.Throttle[0])); tw > maxEnd {
				maxEnd = tw
			}
		} else if a.RuntimeBlocked || a.QuotaStatus == "exhausted" {
			if maxEnd < 10 {
				maxEnd = 10
			}
		}
	}

	l := lsViewLayout{
		hasShort: hasShort,
		end:      minInt(24, maxInt(10, maxEnd+1)),
	}
	if hasPlan && maxInner >= 76 {
		l.plan = 9
	}
	// 行内前缀固定占用：2 (游标) + 2 (状态点) + 6 (#ID) + 2 (右侧间隔)
	const leadFixed = 2 + 2 + 6 + 2

	switch {
	case hasShort && maxInner >= 92:
		l.meters = 2
		l.identity = minInt(28, maxInt(16, maxIdent+3))
		rem := maxInner - leadFixed - l.identity - l.plan - l.end
		each := (rem - 2) / 2
		l.meter = maxInt(6, minInt(14, each-6))
	case maxInner >= 64:
		l.meters = 1
		l.identity = minInt(30, maxInt(16, maxIdent+3))
		rem := maxInner - leadFixed - l.identity - l.plan - l.end
		l.meter = maxInt(8, minInt(22, rem-6))
		if l.meter < 8 {
			l.plan = 0
			rem = maxInner - leadFixed - l.identity - l.end
			l.meter = maxInt(6, minInt(18, rem-6))
		}
	default:
		l.meters = 0
		l.plan = 0
		l.identity = maxInt(10, maxInner-leadFixed-l.end)
	}

	// 计算自然版心宽度：窄屏铺满，超宽屏收束到舒适阅读宽度（外留余白，内不空洞）
	naturalInner := leadFixed + l.identity + l.plan + l.meters*(l.meter+6) + l.end
	if naturalInner > maxInner {
		shrink := naturalInner - maxInner
		cutIdent := minInt(shrink, maxInt(0, l.identity-12))
		l.identity -= cutIdent
		shrink -= cutIdent
		if shrink > 0 && l.meters > 0 {
			per := (shrink + l.meters - 1) / l.meters
			l.meter = maxInt(6, l.meter-per)
		}
		naturalInner = maxInner
	}
	l.outerW = minInt(maxOuter, maxInt(minInt(maxOuter, 68), naturalInner+4))
	return l
}

func lsPlainIdentity(a *lsAccount) string {
	if a == nil {
		return ""
	}
	if a.APIKeyMode {
		if h := lsHost(a.BaseURL); h != "" {
			return lsCleanLine(h)
		}
		return lsCleanLine(a.Account.DisplayName)
	}
	best := ""
	for _, s := range append(append([]string(nil), a.IdentityVariants...), a.Account.Email, a.Account.DisplayName) {
		c := lsCleanLine(s)
		if displayWidth(c) > displayWidth(best) {
			best = c
		}
	}
	if best != "" {
		return best
	}
	return "未识别身份"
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
			} else if !l.hasShort && w.long != nil {
				row += lsMeterCell(p, w.long, a.Account.Provider, l.meter) + " "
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
		{"↑ ↓ ← →", "选择账号卡片 / 行（详情内 ←→ 切换上下账号）"},
		{"Enter", "打开 / 关闭交互式账号详情工作室"},
		{"!", "直达顶部轮播的警示账号并打开详情"},
		{", / .", "手动切换上一条 / 下一条警示账号"},
		{"v", "切换卡片网格 / 紧凑表格"},
		{"详情 r / d / e", "刷新上游实时额度 / 设为默认 / 启用停用（二次确认）"},
		{"详情 u / m / c", "直达厂商用量看板 / 模型目录 / 复制刷新命令"},
		{"y", "复制当前选中账号引用"},
		{"Tab / Shift Tab", "切换状态筛选"},
		{"鼠标", "点警示条直达详情、单击选行/卡、双击详情、滚轮翻页"},
		{"pgup pgdn", "翻页"},
		{"home end", "首个 / 末个账号"},
		{"/", "筛选账号、套餐、状态"},
		{"Ctrl+K", "打开全局快速跳转 / 查找"},
		{"esc", "取消确认 / 关闭详情 / 清空筛选 / 退出"},
		{"r", "刷新列表与用量"},
		{"?", "打开 / 关闭本页"},
		{"q", "退出"},
	}
	if back {
		for i := range keys {
			switch keys[i].key {
			case "esc":
				keys[i].label = "关闭详情 / 清空筛选 / 返回 Server"
			case "q":
				keys[i].label = "返回 Server"
			}
		}
	}
	lines := make([]string, 0, len(keys)+3)
	for _, k := range keys {
		lines = append(lines, ofPad(ofInk(p, k.key, ofText), 18)+ofDimText(p, k.label))
	}
	note := "首帧只读本地账号索引，7 日用量波形与额度在后台补算。"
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
	m.cardHits = nil
	m.navHits = nil
	m.footerHits = nil
	groups := m.filteredGroups()
	flat := m.flatAccounts()
	m.ensureSelection(flat)
	ok, active, throttled, errs, disabled, total := lsCountSummary(m)
	grow, _ := ofGrowFactor(m.growStart, now)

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
	var navRow, ruleRow string
	if m.returnToServers {
		detail := strings.TrimPrefix(origin, "Server · ")
		var backW int
		navRow, ruleRow, m.navHits, backW = ofRenderNavDockWithBackRule(p, "‹ Server", detail, s.avail, 3, 2)
		m.hits = append(m.hits, lsHit{x: 3, y: 2, width: backW, action: "back-servers"})
	} else {
		navRow, ruleRow, m.navHits = ofRenderNavDockWithRule(p, ofViewAccounts, "", s.avail, 3, 2)
	}
	top := []string{s.row(ofTopBar(p, s.avail, "账号", stats)), s.row(navRow), s.row(ruleRow)}

	layout := resolveLSViewFor(flat, s.main)
	tableOuterW := layout.outerW
	inner := maxInt(20, tableOuterW-4)

	// 页头：标题 + 同步时间 + 状态提示 / 筛选标签轨 + 右侧可交互轮播警示栏 / 列头。
	pill := ""
	if m.toast != "" && now.Before(m.toastUntil) {
		tt := m.toastTone
		if tt == ([3]int{}) {
			tt = ofGood
		}
		pill = ofPill(p, m.toast, tt)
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
	mainStartX := 3
	if s.side > 0 {
		mainStartX += s.side + 2
	}
	headRowY := len(top) + 1
	tabRowY := len(top) + 2
	third := m.tabsLine(p, s.main, mainStartX, tabRowY)
	alerts := lsCollectAlerts(m, now)
	switch {
	case m.editing:
		query := truncateInputTail(m.query, maxInt(4, s.main-30))
		third = ofEnds(ofInk(p, "❯", ofPink)+" "+query+ofInk(p, "▏", ofPink), ofWhisperText(p, "enter 保留  esc 清空"), s.main)
	case strings.TrimSpace(m.query) != "":
		third = ofDimText(p, "筛选 ") + ofInk(p, "❯", ofPink) + " " + ofHeroInk(p, lsCleanLine(m.query))
	default:
		if !m.help && !m.detail && (m.finder == nil || !m.finder.open) && len(alerts) > 0 {
			tabW := ofSize(third)
			alertBudget := s.main - tabW - 2
			if alertBudget >= 24 {
				alertStr, alertHits := lsRenderAlertTicker(p, m, alerts, alertBudget, mainStartX+s.main, tabRowY)
				if alertStr != "" {
					third = ofEnds(third, alertStr, s.main)
					m.hits = append(m.hits, alertHits...)
				}
			} else if pill == "" {
				// 极窄终端下退化到页头紧凑提示，仍保持精准模型池口径与可点击跳转
				cur := alerts[maxInt(0, m.alertIdx)%len(alerts)]
				m.activeAlertKey = cur.AccountKey
				pill = ofPill(p, cur.Icon+" "+ofCut(cur.Summary, 24)+" ↗", cur.Tone)
			}
		} else if len(alerts) == 0 {
			m.activeAlertKey = ""
		}
	}
	useCards := !m.tableMode && s.main >= 62 && !m.help && !m.detail && (m.finder == nil || !m.finder.open)
	modeHint := ""
	if !m.help && !m.detail && (m.finder == nil || !m.finder.open) && s.main >= 62 {
		modeIdx := 0
		if !useCards {
			modeIdx = 1
		}
		var modeHits []terminalActionHit
		modeHint, modeHits = ofRenderModeSwitch(
			p,
			[2]ofModeOpt{
				{Icon: "⊞", Label: "卡片", Action: "mode-cards"},
				{Icon: "☰", Label: "列表", Action: "mode-table"},
			},
			modeIdx, "v", mainStartX+s.main, headRowY,
		)
		for _, mh := range modeHits {
			m.hits = append(m.hits, lsHit{x: mh.x, y: mh.y, width: mh.width, action: mh.action})
		}
	}
	columns := ""
	if !useCards && layout.meters > 0 && !m.help && !m.detail && (m.finder == nil || !m.finder.open) {
		// 精确对齐卡片内容：2(左框+空) + 2(游标) + 2(状态点+空) + 6(#ID) + identity + plan
		lead := strings.Repeat(" ", 2+2+2+6+layout.identity+layout.plan)
		var colBar string
		if layout.meters == 2 {
			colBar = lead + ofPad(ofDimText(p, "5 小时"), layout.meter+6) + ofDimText(p, "周期")
		} else if !layout.hasShort {
			colBar = lead + ofDimText(p, "周期额度")
		} else {
			colBar = lead + ofDimText(p, "最紧窗口")
		}
		columns = ofEnds(colBar, ofDimText(p, "状态 · 恢复")+"  ", tableOuterW)
	}
	titleLeft := ofHeroInk(p, "账号") + "  " + ofWhisperText(p, sub)
	if pill != "" {
		titleLeft += "  " + pill
	}
	head := []string{ofEnds(titleLeft, modeHint, s.main), third}
	if columns != "" {
		head = append(head, columns)
	} else {
		head = append(head, "")
	}

	mid := height - len(top) - 2
	room := maxInt(1, mid-len(head))

	// 主体：全局查找 / 键位帮助 / 账号详情 / 整页不腰斩卡片网格 / 宋式紧凑表格。
	body := make([]string, 0, 64)
	keepFrom, keepTo := -1, -1
	var cardRanges map[string][2]int
	var tableRowRanges map[string][2]int
	var detailHits []lsDetailLineHit
	m.gridCols = 1
	switch {
	case m.finder != nil && m.finder.open:
		m.cardPages, m.cardTotalPages = nil, 0
		body = m.finder.render(p, s.main, maxInt(10, room), len(top)+len(head)+1)
	case m.help:
		m.cardPages, m.cardTotalPages = nil, 0
		body = lsViewHelp(p, s.main, m.returnToServers, m.data.Source != nil)
	case m.detail:
		m.cardPages, m.cardTotalPages = nil, 0
		body, detailHits = lsRenderDetailStudio(p, m, m.selectedAccount(flat), flat, s.main, now)
	case useCards:
		var pageKeys [][]string
		var activePage int
		body, cardRanges, m.gridCols, pageKeys, activePage = lsRenderAccountCardsPaged(p, m, flat, s.main, room, grow, now)
		m.cardPages = pageKeys
		m.cardPage = activePage
		m.cardTotalPages = len(pageKeys)
	default:
		m.cardPages, m.cardTotalPages = nil, 0
		tableRowRanges = make(map[string][2]int, len(flat))
		if len(groups) == 0 {
			msg := "当前范围暂无账号"
			if strings.TrimSpace(m.query) != "" {
				msg = "没有匹配「" + truncateDisplay(m.query, 28) + "」的账号，Esc 清空筛选"
			}
			body = append(body, ofCard(p, "", []string{ofDimText(p, msg)}, s.main, ofToneDim)...)
		}
		baseByProvider := make(map[string]int)
		for _, a := range lsBaseAccounts(m.data) {
			baseByProvider[a.Account.Provider]++
		}
		for gi, group := range groups {
			if gi > 0 {
				body = append(body, "")
			}
			tone := ofToneDim
			lines := make([]string, 0, len(group.accounts)*2)
			cardStart := len(body)
			for _, a := range group.accounts {
				activity := lsAccountActivity(a, m.activities)
				if b := lsStatusBucket(a, activity); b == "error" {
					tone = ofToneWarn
				}
				k := lsAccountKey(a)
				sel := k == m.selectedKey
				rowStart := cardStart + 1 + len(lines)
				rowLine := ofCursor(p, sel) + lsViewRow(p, layout, a, activity, lsRotationFor(a, m.rotationStart, now), m.animFrame, maxInt(12, inner-2))
				lines = append(lines, ofPick(sel, rowLine))
				resets := lsResetRows(p, a, inner, now)
				for _, r := range resets {
					lines = append(lines, ofCut(r, inner))
				}
				rowEnd := cardStart + len(lines)
				tableRowRanges[k] = [2]int{rowStart, rowEnd}
				if sel {
					keepFrom, keepTo = rowStart, rowEnd
				}
			}
			if len(lines) == 0 {
				lines = append(lines, ofDimText(p, "该分组暂无可见账号"))
			}
			count := fmt.Sprintf(", %d", len(group.accounts))
			if strings.TrimSpace(m.query) != "" {
				count = fmt.Sprintf(", %d / %d", len(group.accounts), baseByProvider[group.provider])
			}
			title := ofNamed(p, group.provider, "", true) + ofDimText(p, count)
			body = append(body, ofCard(p, title, lines, tableOuterW, tone)...)
		}
	}

	actions := []terminalAction{
		{"↑↓←→", "选择", ""},
		{"Enter", "详情", "enter"},
		{"v", "卡片/列表", "v"},
		{"Tab", "状态", "tab"},
		{"/", "筛选", "/"},
		{"y", "复制", "y"},
		{"Ctrl+K", "跳转", "ctrl-k"},
		{"?", "键位", "?"},
		{"q", "退出", "q"},
	}
	if m.activeAlertKey != "" {
		actions = append([]terminalAction{{"!", "警示直达", "!"}}, actions...)
	}
	switch {
	case m.finder != nil && m.finder.open:
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", "enter"}, {"Esc", "关闭查找", "esc"}}
	case m.detail:
		actions = []terminalAction{
			{"←→", "切账号", ""},
			{"r", "刷新额度", "detail-refresh-usage"},
			{"d", "设为默认", "detail-set-default"},
			{"e", "启停", "detail-toggle-enabled"},
			{"u", "用量", "detail-open-usage"},
			{"m", "模型", "detail-open-models"},
			{"y", "复制", "detail-copy-ref"},
			{"Esc", "返回", "esc"},
		}
	case m.help:
		actions = []terminalAction{{"Esc", "返回", "esc"}, {"?", "关闭", "?"}, {"q", "退出", "q"}}
	case m.editing:
		actions = []terminalAction{{"Enter", "保留筛选", "enter"}, {"Ctrl+U", "清空", "ctrl-u"}, {"Esc", "清空并退出", "esc"}}
	}
	if m.returnToServers && !m.editing && !m.detail && (m.finder == nil || !m.finder.open) {
		actions[len(actions)-1] = terminalAction{"q / Esc", "返回 Server", "q"}
	}

	var window []string
	var offset int
	if useCards {
		// 卡片模式按整页渲染，整页直接展示，绝不裁切半截卡片
		window = body
		if len(window) > room {
			window = window[:room]
		}
		offset = 0
		m.scrollStart, m.scrollEnd, m.scrollTotal, m.pageSize = 0, len(window), len(window), room
	} else {
		kf, kt := keepFrom, keepTo
		if m.freeScroll {
			kf, kt = -1, -1
		}
		window, offset = ofWindow(body, room, m.offset, kf, kt)
		m.scrollStart, m.scrollEnd, m.scrollTotal, m.pageSize = offset, offset+len(window), len(body), room
	}
	if m.detail && len(detailHits) > 0 {
		for _, dh := range detailHits {
			visRow := dh.lineIdx - offset
			if visRow < 0 || visRow >= len(window) {
				continue
			}
			m.hits = append(m.hits, lsHit{
				x:      mainStartX + dh.relX,
				y:      len(top) + len(head) + visRow + 1,
				width:  dh.width,
				action: dh.action,
			})
		}
	}
	if !useCards && !m.detail && !m.help && len(tableRowRanges) > 0 {
		for k, rg := range tableRowRanges {
			visStart := maxInt(rg[0]-offset, 0)
			visEnd := minInt(rg[1]-offset, len(window)-1)
			if visEnd < visStart {
				continue
			}
			m.cardHits = append(m.cardHits, lsCardHit{
				x:      mainStartX,
				y:      len(top) + len(head) + visStart + 1,
				width:  tableOuterW,
				height: visEnd - visStart + 1,
				key:    k,
			})
		}
	}
	if useCards && len(cardRanges) > 0 {
		halfW := (s.main - ofCardGap) / 2
		pageKeyList := flat
		if m.cardPage >= 0 && m.cardPage < len(m.cardPages) {
			byKey := make(map[string]*lsAccount, len(flat))
			for _, a := range flat {
				byKey[lsAccountKey(a)] = a
			}
			pageKeyList = make([]*lsAccount, 0, len(m.cardPages[m.cardPage]))
			for _, k := range m.cardPages[m.cardPage] {
				if a := byKey[k]; a != nil {
					pageKeyList = append(pageKeyList, a)
				}
			}
		}
		for idx, a := range pageKeyList {
			k := lsAccountKey(a)
			rg, ok := cardRanges[k]
			if !ok {
				continue
			}
			visStart := maxInt(rg[0], 0)
			visEnd := minInt(rg[1], len(window)-1)
			if visEnd < visStart {
				continue
			}
			x := mainStartX
			w := s.main
			if m.gridCols == 2 {
				w = halfW
				if idx%2 == 1 {
					x = mainStartX + halfW + ofCardGap
					w = s.main - halfW - ofCardGap
				}
			}
			m.cardHits = append(m.cardHits, lsCardHit{
				x:      x,
				y:      len(top) + len(head) + visStart + 1,
				width:  w,
				height: visEnd - visStart + 1,
				key:    k,
			})
		}
	}
	right := now.Format("15:04")
	hasPager := false
	if useCards && m.cardTotalPages > 1 {
		right = fmt.Sprintf("‹ %d/%d ›", m.cardPage+1, m.cardTotalPages)
		hasPager = true
	} else if !useCards && len(body) > room {
		right = lsPageLabel(offset, room, len(body))
		hasPager = true
	}
	if hasPager {
		rw := ofSize(right)
		x := 3 + s.avail - rw
		half := maxInt(2, rw/2)
		m.hits = append(m.hits,
			lsHit{x: x, y: height, width: half, action: "prev-page"},
			lsHit{x: x + half, y: height, width: maxInt(2, rw-half), action: "next-page"},
		)
	}
	footBar, footHits := terminalActionBar(p, actions, right, s.avail, 3, height)
	m.footerHits = footHits
	foot := []string{s.row(""), s.row(footBar)}

	s.sideLines = lsSideLines(p, m, collectLSGroups(m.data, ""), s.side, mid, len(top)+1, ok, active, throttled, errs, disabled)
	mainLines := append(append([]string(nil), head...), window...)
	out := append(append([]string(nil), top...), s.compose(mainLines, mid, ofBrandSignature(p, ""))...)
	out = append(out, foot...)
	if len(out) > height {
		out = out[:height]
	}
	return out, offset, room
}

func lsSideLines(p pickerPalette, m *lsScreenModel, groups []lsGroup, width, availRows, sideStartY int, ok, active, throttled, errs, disabled int) []string {
	if width <= 0 {
		return nil
	}
	lines := make([]string, 0, 28)
	// 本机模式：顶部附带 OpenFactory 风格近 7 日迷你 Braille 用量波形
	if m.data.Source == nil && availRows >= 28 && len(m.usageDays7) > 0 {
		hasAny := false
		for _, v := range m.usageDays7 {
			if v > 0 {
				hasAny = true
				break
			}
		}
		if hasAny {
			m.hits = append(m.hits, lsHit{x: 3, y: sideStartY + len(lines), width: width, action: "open-usage"})
			lines = append(lines, ofHeading(p, "USAGE · 7D", "s", width, false))
			if m.usageWeekLabel != "" {
				lines = append(lines, " "+ofDimText(p, ofCut(m.usageWeekLabel, width-1)))
			}
			for _, row := range ofCurve(p, m.usageDays7, maxInt(10, width-2), 3, ofDeep, ofPink, 1.0, 0) {
				m.hits = append(m.hits, lsHit{x: 3, y: sideStartY + len(lines), width: width, action: "open-usage"})
				lines = append(lines, " "+row)
			}
			lines = append(lines, "")
		}
	}
	lines = append(lines, ofHeading(p, "PROVIDER", "可用", width, false))
	maxProv := 10
	if availRows < 28 {
		maxProv = 7
	}
	for i, g := range groups {
		if i >= maxProv {
			lines = append(lines, ofDimText(p, fmt.Sprintf("   还有 %d 家", len(groups)-maxProv)))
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
			name = ofSolidChip(p, ofBrandOf(g.provider).name, ofPink)
		}
		m.hits = append(m.hits, lsHit{x: 3, y: sideStartY + len(lines), width: width, provider: g.provider, action: "provider"})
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
			label = ofSolidChip(p, it.label, ofPink)
		}
		m.hits = append(m.hits, lsHit{x: 3, y: sideStartY + len(lines), width: width, tab: index + 1, action: "tab"})
		lines = append(lines, ofEnds(label, n, width))
	}
	return lines
}

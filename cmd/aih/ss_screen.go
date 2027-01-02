package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// ss_screen.go：aih ss 的整屏渲染（OpenFactory「Who is doing what」版式）。
// 顶栏：■ AI Home 会话雷达 + 右侧状态点；左侧导航栏（宽 >= 100 列）：项目 / Provider / 额度；
// 主列：粗体标题 + 暗色副标题，按「待你处理 / 运行中 / 空闲 / 最近结束」分区的细线卡片，
// 每个会话两行（符号·厂商·账号·标题·时间 / 最新消息·项目·会话 ID）；底栏纯文字键位。
// 选中行整行抬升；只有「待你处理」卡片的边框用暖色。仅渲染真实会话数据。

type ssCounts struct {
	running, waiting, idle, quiet, ended int
}

func ssCount(rows []persistent.SessionRow) ssCounts {
	var c ssCounts
	for _, row := range rows {
		switch globalSessionState(row).Kind {
		case "running":
			c.running++
		case "waiting":
			c.waiting++
		case "ended":
			c.ended++
		default:
			c.idle++
			if _, ok := pickerQuietDuration(row); ok {
				c.quiet++
			}
		}
	}
	return c
}

func ssProjectName(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "无项目"
	}
	base := filepath.Base(path)
	if base == "." || base == "/" || base == "" {
		return path
	}
	return base
}

// buildSessionScreen 返回整屏行；height <= 0 时不裁剪（供非交互渲染与测试复用）。
func buildSessionScreen(state *pickerState, labels map[string]string, width, height int) []string {
	state.hits = nil
	state.navHits = nil
	state.bodyRows = make(map[int]int)
	if width < 24 || height > 0 && height < 8 {
		return []string{ofCut("终端窗口过小，请放大 · q 退出", maxInt(1, width-1))}
	}
	p := newPickerPalette()
	s := newOFScreen(p, width)
	base := state.baseVisibleRows()
	visible := state.visibleRows()
	counts := ssCount(base)

	stats := make([]ofStat, 0, 3)
	stats = append(stats, ofStat{dot: ofGood, words: fmt.Sprintf("%d 运行中", counts.running)})
	if counts.quiet > 0 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 安静", counts.quiet), hot: true})
	}
	if counts.waiting > 0 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 待你处理", counts.waiting), hot: true})
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewSessions, "", s.avail, 3, 2)
	state.navHits = navHits
	top := []string{s.row(ofTopBar(p, s.avail, "会话雷达", stats)), s.row(navLine), s.row(ruleLine)}

	head := ssMainHead(p, state, s.main, len(base), len(visible))
	var body []string
	keepFrom, keepTo := -1, -1
	if state.finder != nil && state.finder.open {
		room := maxInt(10, height-len(top)-len(head)-2)
		if height <= 0 {
			room = 18
		}
		body = state.finder.render(p, s.main, room, len(top)+len(head)+1)
	} else {
		body, keepFrom, keepTo = ssMainBody(p, state, labels, visible, s.main)
	}

	foot := []string{s.row(""), s.row(ofFoot(p, ssFootKeys(state), time.Now().Format("15:04"), s.avail))}

	s.sideLines = ssSideLines(p, state, base, labels, s.side)
	brand := ofBrandSignature(p, "")

	if height <= 0 {
		mainLines := append(append([]string(nil), head...), body...)
		out := append(append([]string(nil), top...), s.compose(mainLines, len(mainLines), brand)...)
		return append(out, foot...)
	}
	mid := height - len(top) - len(foot)
	if mid < len(head)+1 {
		mid = len(head) + 1
	}
	if state.manualScroll {
		keepFrom, keepTo = -1, -1
	}
	window, offset := ofWindow(body, mid-len(head), state.scrollOffset, keepFrom, keepTo)
	state.scrollOffset = offset
	if len(body) > mid-len(head) {
		foot[len(foot)-1] = s.row(ofFoot(p, ssFootKeys(state), lsPageLabel(offset, maxInt(1, mid-len(head)), len(body)), s.avail))
	}
	state.pageSize = maxInt(1, (mid-len(head))/2)
	x := 3
	if s.side > 0 {
		x += s.side + 2
	}
	for bodyLine, index := range state.bodyRows {
		if bodyLine >= offset && bodyLine < offset+len(window) {
			state.hits = append(state.hits, ssHit{x: x, y: len(top) + len(head) + bodyLine - offset + 1, width: s.main, index: index})
		}
	}
	mainLines := append(append([]string(nil), head...), window...)
	out := append(append([]string(nil), top...), s.compose(mainLines, mid, brand)...)
	out = append(out, foot...)
	if len(out) > height {
		out = out[:height]
	}
	return out
}

// ssMainHead：固定的三行页头（标题 / 副标题 / 过滤输入）。
func ssMainHead(p pickerPalette, state *pickerState, width, total, shown int) []string {
	right := ""
	switch {
	case state.confirm != nil:
		right = ofPill(p, "! "+state.confirm.label, ofWarn)
	case state.toast != "":
		right = ofPill(p, "· "+state.toast, ofGood)
	default:
		if row := state.current(); row != nil {
			if fact, ok := state.usageFacts[strings.TrimSpace(row.AccountRef)]; ok {
				right = ssUsageSummary(p, row.Provider, fact)
			}
		}
	}
	title := "谁在做什么"
	if state.finder != nil && state.finder.open {
		title = "全局跳转 / 菜单"
	} else if state.help {
		title = "键位"
	}
	sub := fmt.Sprintf("活跃持久会话（%d）· 按需要你的程度排序", total)
	if state.filtering || strings.TrimSpace(state.filterQuery) != "" {
		sub = fmt.Sprintf("过滤会话（%d/%d）· Esc 清除过滤", shown, total)
	}
	third := ""
	switch {
	case state.filtering:
		inputWidth := maxInt(4, width-40)
		query := truncateInputTail(state.filterQuery, inputWidth)
		third = ofInk(p, "❯", ofPink) + " " + query + ofInk(p, "▏", ofPink)
		if ghost := state.filterGhostSuffix(); ghost != "" && displayWidth(query)+displayWidth(ghost) <= inputWidth {
			third += ofDimText(p, ghost)
		}
		third = ofEnds(third, ofDimText(p, "tab 补全"), width)
	case strings.TrimSpace(state.filterQuery) != "":
		third = ofDimText(p, "过滤 ") + ofInk(p, "❯", ofPink) + " " + ofBold(p, lsCleanLine(state.filterQuery))
	}
	return []string{ofEnds(ofBold(p, title), right, width), ofDimText(p, sub), third}
}

func ssUsageSummary(p pickerPalette, provider string, fact pickerUsageFact) string {
	from, to := ofHeat(fact.remainPct, provider)
	label := strings.TrimSpace(fact.label)
	if label == "" {
		label = "额度"
	}
	return ofDimText(p, label+" 余 ") + ofMeter(p, fact.remainPct, 8, from, to) + " " + ofPercent(p, fact.remainPct)
}

// ssMainBody：分区卡片（或速查 / 空态），并返回选中会话在 body 中的行区间。
func ssMainBody(p pickerPalette, state *pickerState, labels map[string]string, visible []persistent.SessionRow, width int) ([]string, int, int) {
	if state.help {
		return ssHelpCard(p, width), -1, -1
	}
	body := make([]string, 0, len(visible)*2+16)
	keepFrom, keepTo := -1, -1
	if state.detail {
		if row := state.current(); row != nil {
			detail := ssDetailCard(p, *row, labels, state, width)
			keepFrom, keepTo = 0, len(detail)-1
			body = append(body, detail...)
		}
	}
	if len(visible) == 0 {
		msg := "当前没有活跃的持久会话。"
		if state.loading {
			msg = ofSpinner(p, state.animationFrame) + " " + ofDimText(p, "正在读取会话 …")
		} else if strings.TrimSpace(state.filterQuery) != "" {
			msg = "没有匹配「" + truncateDisplay(state.filterQuery, 24) + "」的会话，Esc 清除过滤"
		}
		return append(body, ofCard(p, "", []string{ofDimText(p, msg)}, width, ofToneDim)...), keepFrom, keepTo
	}

	type bucket struct{ start, end, rank int }
	var runs []bucket
	for i, row := range visible {
		rank := pickerAttentionRank(globalSessionState(row).Kind)
		if len(runs) == 0 || runs[len(runs)-1].rank != rank {
			runs = append(runs, bucket{start: i, end: i + 1, rank: rank})
		} else {
			runs[len(runs)-1].end = i + 1
		}
	}
	inner := width - 4
	for _, run := range runs {
		rows := visible[run.start:run.end]
		names := 0
		for _, row := range rows {
			names = maxInt(names, ofSize(ssWho(row, labels)))
		}
		names = minInt(names, inner*35/100)
		lines := make([]string, 0, len(rows)*2)
		selectedAt := -1
		for i, row := range rows {
			index := run.start + i
			selected := index == state.selected
			if selected {
				selectedAt = len(lines)
			}
			depth := 0
			if row.Subagent && state.childCount(row.ParentID) > 0 {
				depth = 1
			}
			hasChildren := state.childCount(row.NativeID) > 0
			expanded := state.expanded[strings.TrimSpace(row.NativeID)]
			lines = append(lines, ssRowLines(p, row, labels, selected, names, inner, state.animationFrame, depth, hasChildren, expanded, state.filterQuery)...)
		}
		title, tone := ssBucketTitle(run.rank, rows)
		if len(body) > 0 {
			body = append(body, "")
		}
		cardStart := len(body)
		if selectedAt >= 0 && keepFrom < 0 {
			keepFrom = cardStart + 1 + selectedAt
			if selectedAt == 0 {
				keepFrom = cardStart
			}
			keepTo = cardStart + 1 + selectedAt + 1
		}
		for i := range rows {
			line := cardStart + 1 + i*2
			state.bodyRows[line] = run.start + i
			state.bodyRows[line+1] = run.start + i
		}
		body = append(body, ofCard(p, title, lines, width, tone)...)
	}
	return body, keepFrom, keepTo
}

func ssBucketTitle(rank int, rows []persistent.SessionRow) (string, ofTone) {
	switch rank {
	case 0:
		return fmt.Sprintf("待你处理, %d", len(rows)), ofToneWarn
	case 1:
		return fmt.Sprintf("运行中, %d", len(rows)), ofToneDim
	case 2:
		quiet := 0
		for _, row := range rows {
			if _, ok := pickerQuietDuration(row); ok {
				quiet++
			}
		}
		if quiet > 0 {
			return fmt.Sprintf("空闲, %d · %d 安静", len(rows), quiet), ofToneDim
		}
		return fmt.Sprintf("空闲, %d", len(rows)), ofToneDim
	default:
		return fmt.Sprintf("最近结束, %d", len(rows)), ofToneDim
	}
}

func ssWho(row persistent.SessionRow, labels map[string]string) string {
	who := ofBrandOf(row.Provider).name
	if account := strings.TrimSpace(globalSessionAccount(row, labels)); account != "" && account != "-" {
		who += " " + account
	}
	return who
}

func ssSign(p pickerPalette, row persistent.SessionRow, frame int) string {
	switch globalSessionState(row).Kind {
	case "running":
		return ofSpinner(p, frame)
	case "waiting":
		return ofInk(p, "!", ofWarn)
	case "ended":
		return ofInk(p, "✓", ofGood)
	default:
		if _, ok := pickerQuietDuration(row); ok {
			return ofInk(p, "○", ofWarn)
		}
		return ofDimText(p, "○")
	}
}

// ssRowLines：一个会话两行。第一行 符号 厂商·账号 标题 … 时间；第二行 最新消息 … 项目 · 会话 ID。
func ssRowLines(
	p pickerPalette,
	row persistent.SessionRow,
	labels map[string]string,
	selected bool,
	names int,
	width int,
	frame int,
	depth int,
	hasChildren bool,
	expanded bool,
	filterQuery string,
) []string {
	gutter := ofCursor(p, selected)
	b := ofBrandOf(row.Provider)
	account := strings.TrimSpace(globalSessionAccount(row, labels))
	whoPlain := b.name
	who := ofBold(p, b.name)
	if account != "" && account != "-" {
		whoPlain += " " + account
		who += " " + ofDimText(p, account)
	}
	whoCell := ""
	if names > 0 {
		whoCell = ofPad(ofCut(who, names), names) + "  "
		if ofSize(whoPlain) > names {
			whoCell = ofPad(ofCut(ofBold(p, whoPlain), names), names) + "  "
		}
	}

	title := globalSessionTitle(row)
	switch {
	case depth > 0:
		prefix := "↳ "
		if name := strings.TrimSpace(row.AgentName); name != "" {
			prefix += name + " · "
		}
		title = prefix + title
	case hasChildren && expanded:
		title = "▾ " + title
	case hasChildren:
		title = "▸ " + title
	}

	end := ""
	quietSince, quiet := pickerQuietDuration(row)
	if quiet {
		end = ofInk(p, "安静 "+quietDurationLabel(quietSince), ofWarn)
	} else {
		end = ofDimText(p, relativeTimeLabel(sessionActivityMillis(row), time.Now()))
	}
	lead := gutter + ssSign(p, row, frame) + " " + ofMark(p, row.Provider) + " " + whoCell
	titleRoom := maxInt(4, width-ofSize(lead)-ofSize(end)-1)
	plainTitle := truncateDisplay(title, titleRoom)
	titleStyled := ofBold(p, plainTitle)
	if strings.TrimSpace(filterQuery) != "" {
		titleStyled = highlightPickerTitleWithPalette(plainTitle, titleHighlightPositions(plainTitle, filterQuery), true, p)
	}
	first := ofEnds(lead+titleStyled, end, width)

	latest := strings.TrimSpace(pickerLatestMessage(row))
	if latest == "-" || latest == "" {
		latest = sessionOriginLabel(row)
	}
	where := ssProjectName(sessionProjectPath(row))
	if id := shortSessionID(row.NativeID); id != "" {
		where += " · " + id
	}
	indent := strings.Repeat(" ", 2+2+2+maxInt(0, names+2))
	if names == 0 {
		indent = "      "
	}
	latestStyled := ofDimText(p, truncateDisplay(latest, maxInt(4, width-ofSize(indent)-ofSize(where)-2)))
	if strings.HasPrefix(latest, "AI · ") {
		latestStyled = ofInk(p, "AI", ofGood) + ofDimText(p, truncateDisplay(strings.TrimPrefix(latest, "AI"), maxInt(4, width-ofSize(indent)-ofSize(where)-4)))
	} else if strings.HasPrefix(latest, "我 · ") {
		latestStyled = ofInk(p, "我", ofPink) + ofDimText(p, truncateDisplay(strings.TrimPrefix(latest, "我"), maxInt(4, width-ofSize(indent)-ofSize(where)-4)))
	}
	second := ofEnds(indent+latestStyled, ofDimText(p, where), width)
	return []string{ofPick(selected, first), ofPick(selected, second)}
}

// ssSideLines：左侧导航栏（项目 1-9 / Provider / 额度），只用会话里的真实数据。
func ssSideLines(p pickerPalette, state *pickerState, base []persistent.SessionRow, labels map[string]string, width int) []string {
	if width <= 0 {
		return nil
	}
	lines := []string{ofHeading(p, "项目", "1-9", width, false)}
	type proj struct {
		path                    string
		count, running, waiting int
	}
	order := make([]string, 0)
	byPath := make(map[string]*proj)
	for _, row := range state.visibleRows() {
		path := sessionProjectPath(row)
		item, ok := byPath[path]
		if !ok {
			item = &proj{path: path}
			byPath[path] = item
			order = append(order, path)
		}
		item.count++
		switch globalSessionState(row).Kind {
		case "running":
			item.running++
		case "waiting":
			item.waiting++
		}
	}
	for i, path := range order {
		if i >= 9 {
			lines = append(lines, ofDimText(p, fmt.Sprintf("   还有 %d 个项目", len(order)-9)))
			break
		}
		item := byPath[path]
		sign := ofDimText(p, "○")
		if item.waiting > 0 {
			sign = ofInk(p, "!", ofWarn)
		} else if item.running > 0 {
			sign = ofSpinner(p, state.animationFrame)
		}
		name := ssProjectName(path)
		if path == state.activeProject {
			name = ofBold(p, name)
		}
		left := ofDimText(p, fmt.Sprint(i+1)) + " " + sign + " " + name
		state.hits = append(state.hits, ssHit{x: 3, y: 3 + len(lines), width: width, project: i + 1})
		lines = append(lines, ofEnds(" "+left, ofDimText(p, fmt.Sprint(item.count)), width))
	}
	if len(order) == 0 {
		lines = append(lines, ofDimText(p, "   暂无"))
	}

	providerCount := make(map[string]int)
	providerOrder := make([]string, 0)
	for _, row := range base {
		key := strings.ToLower(strings.TrimSpace(row.Provider))
		if _, ok := providerCount[key]; !ok {
			providerOrder = append(providerOrder, key)
		}
		providerCount[key]++
	}
	if len(providerOrder) > 0 {
		lines = append(lines, "", ofHeading(p, "PROVIDER", "", width, false))
		for i, provider := range providerOrder {
			if i >= 6 {
				lines = append(lines, ofDimText(p, fmt.Sprintf("   还有 %d 家", len(providerOrder)-6)))
				break
			}
			lines = append(lines, ofEnds(" "+ofNamed(p, provider, "", false), ofDimText(p, fmt.Sprint(providerCount[provider])), width))
		}
	}

	if len(state.usageFacts) > 0 {
		seen := make(map[string]bool)
		quota := make([]string, 0)
		for _, row := range base {
			ref := strings.TrimSpace(row.AccountRef)
			fact, ok := state.usageFacts[ref]
			if !ok || seen[ref] {
				continue
			}
			seen[ref] = true
			if len(quota) >= 5 {
				break
			}
			account := strings.TrimSpace(globalSessionAccount(row, labels))
			if account == "-" {
				account = ""
			}
			from, to := ofHeat(fact.remainPct, row.Provider)
			left := " " + ofMark(p, row.Provider) + " " + ofCut(strings.TrimSpace(ofBrandOf(row.Provider).name+" "+account), maxInt(10, width-14))
			right := ofMeter(p, fact.remainPct, 6, from, to) + " " + ofLeft(ofPercent(p, fact.remainPct), 4)
			quota = append(quota, ofEnds(left, right, width))
		}
		if len(quota) > 0 {
			lines = append(lines, "", ofHeading(p, "额度", "余量", width, false))
			lines = append(lines, quota...)
		}
	}
	return lines
}

func ssFootKeys(state *pickerState) []ofKey {
	switch {
	case state.finder != nil && state.finder.open:
		return []ofKey{{"↑↓", "选择"}, {"enter", "跳转"}, {"esc", "关闭菜单"}}
	case state.help:
		return []ofKey{{"esc", "返回"}, {"?", "关闭"}, {"q", "退出"}}
	case state.confirm != nil:
		return []ofKey{{"x", "再按一次确认"}, {"esc", "取消"}, {"q", "退出"}}
	case state.filtering:
		return []ofKey{{"enter", "进入"}, {"tab", "补全"}, {"↑↓", "选择"}, {"ctrl u", "清空"}, {"esc", "清除过滤"}}
	default:
		return []ofKey{{"Tab", "项目"}, {"↑↓", "选择"}, {"enter", "进入"}, {"space", "展开"}, {"d", "详情"}, {"/", "过滤"}, {"Ctrl+K", "菜单"}, {"c", "复制 ID"}, {"y", "复制命令"}, {"x", "关闭"}, {"?", "键位"}, {"q", "退出"}}
	}
}

func ssHelpCard(p pickerPalette, width int) []string {
	groups := []pickerHelpGroup{
		{title: "移动与查看", items: []pickerKeyLabel{
			{"Tab / Shift Tab", "切换项目"}, {"鼠标", "点击选择会话、项目；滚轮滚动"}, {"← →", "翻页"}, {"↑ / k", "上移"}, {"↓ / j", "下移"}, {"enter", "进入并附着到该会话"},
			{"space", "展开 / 收起子代理"}, {"d", "展开 / 收起详情"}, {"1-9", "跳到第 N 个项目"},
		}},
		{title: "过滤", items: []pickerKeyLabel{
			{"/", "开启即时过滤（ctrl k 同效）"}, {"tab", "补全下一个候选"}, {"shift tab", "补全上一个候选"},
			{"ctrl u", "清空搜索词"}, {"esc", "清除过滤"},
		}},
		{title: "复制与关闭", items: []pickerKeyLabel{
			{"c", "复制原生会话 ID"}, {"y", "复制 aih resume 命令"}, {"x", "关闭选中会话（再按确认）"},
			{"X", "清理空闲与已结束（再按确认）"}, {"esc", "取消确认"},
		}},
		{title: "界面", items: []pickerKeyLabel{{"?", "打开 / 关闭本页"}, {"q", "退出，会话继续运行"}, {"ctrl c", "立即退出"}}},
	}
	inner := width - 4
	column := func(list []pickerHelpGroup, w int) []string {
		out := make([]string, 0, 24)
		for gi, g := range list {
			if gi > 0 {
				out = append(out, "")
			}
			out = append(out, ofInk(p, g.title, ofPink))
			for _, it := range g.items {
				out = append(out, ofPad(ofInk(p, it.key, ofText), 12)+ofDimText(p, ofCut(it.label, maxInt(4, w-12))))
			}
		}
		return out
	}
	var lines []string
	if inner >= 72 {
		half := (inner - 4) / 2
		left, right := column(groups[:2], half), column(groups[2:], half)
		for i := 0; i < maxInt(len(left), len(right)); i++ {
			l, r := "", ""
			if i < len(left) {
				l = left[i]
			}
			if i < len(right) {
				r = right[i]
			}
			lines = append(lines, ofPad(l, half)+"    "+r)
		}
	} else {
		lines = column(groups, inner)
	}
	return ofCard(p, "键位", lines, width, ofTonePink)
}

// ssDetailCard：选中会话的详情——最近动态（符号 动作 摘要 … 相对时间）与关键字段。
func ssDetailCard(p pickerPalette, row persistent.SessionRow, labels map[string]string, state *pickerState, width int) []string {
	inner := width - 4
	lines := []string{ofBold(p, globalSessionTitle(row)), ""}
	for _, ev := range pickerDetailEvents(row) {
		lead := p.seg(ev.icon, ev.iconSGR, true) + " " + ofBold(p, ofPad(ev.label, 10)) + "  "
		lines = append(lines, ofEnds(lead+ofDimText(p, ev.summary), ofDimText(p, ev.when), inner))
	}
	lines = append(lines, "")
	facts := []string{
		"provider: " + row.Provider,
		"账号: " + globalSessionAccount(row, labels),
		"状态: " + globalSessionStatus(row),
		"来源: " + sessionOriginLabel(row),
		"路径: " + row.Path,
		fmt.Sprintf("运行时: socket=%s pane=%s", row.Socket, globalSessionID(row)),
		"原生会话 id: " + nonEmptyNativeID(row),
	}
	if fact, ok := state.usageFacts[strings.TrimSpace(row.AccountRef)]; ok {
		facts = append(facts, fmt.Sprintf("额度余量: %s 余 %.0f%%", fact.label, fact.remainPct))
	}
	for _, f := range facts {
		lines = append(lines, ofInk(p, f, ofText))
	}
	return ofCard(p, "详情 · d 收起", lines, width, ofTonePink)
}

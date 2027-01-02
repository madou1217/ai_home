package main

import (
	"fmt"
	"strings"
	"time"
)

func (m *modelsBrowserModel) itemLines(p pickerPalette, index, width int) []string {
	model := m.items[m.visible[index]].model
	prefix := fmt.Sprintf("%*d  ", len(fmt.Sprint(len(m.items))), m.visible[index]+1)
	marker := "  "
	selected := index == m.selected
	if selected {
		marker = ofInk(p, "▸ ", ofPink)
	}
	space := strings.Repeat(" ", displayWidth(prefix)+2)
	lines := []string{}
	for row, line := range terminalWrap(lsCleanLine(model.ID), maxInt(1, width-displayWidth(space))) {
		text := ofInk(p, line, ofText)
		if selected {
			text = ofBold(p, text)
		}
		if m.query != "" {
			text = terminalHighlight(text, m.query, p)
		}
		lead := space
		if row == 0 {
			lead = marker + ofDimText(p, prefix)
		}
		lines = append(lines, lead+text)
	}
	if len(model.Providers) > 0 {
		lines = append(lines, space+ofDimText(p, ofCut(lsCleanLine(strings.Join(model.Providers, ", ")), maxInt(1, width-displayWidth(space)))))
	}
	if selected && p.selectedRowBG() != "" {
		for i, line := range lines {
			lines[i] = p.selectedRowBG() + cliKeepBG(ofPad(line, width), p.selectedRowBG()) + "\x1b[0m"
		}
	}
	return append(lines, "")
}

func (m *modelsBrowserModel) fitEnd(p pickerPalette, start, width, room int) int {
	used, end := 0, start
	for end < len(m.visible) {
		size := len(m.itemLines(p, end, width))
		if end > start && used+size > room {
			break
		}
		used += size
		end++
		if used >= room {
			break
		}
	}
	return end
}

func (m *modelsBrowserModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits, m.navHits, m.rowHits = nil, nil, map[int]int{}
	inner := maxInt(1, width-5)
	row := func(s string) string { return "  " + ofCut(s, inner) }
	if width < 28 || height < 10 {
		hint := "q / Esc 退出"
		if m.back {
			hint = "q / Esc 返回"
		}
		return []string{row("模型工作台 · 请放大终端"), row(hint)}
	}
	changed := m.width != width || m.height != height
	m.width, m.height, m.room = width, height, height-8
	stats := []ofStat{{ofPink, fmt.Sprintf("%d 项", len(m.result.Data)), false}, {ofDeep, "只读缓存", false}}
	lines := []string{row(ofTopBar(p, inner, "模型工作台", stats))}
	scope := "全部 Provider"
	if m.result.Provider != "" {
		scope = m.result.Provider
	}
	if m.result.Harness != "" {
		scope = m.result.Harness + " / " + scope
	}
	if m.result.AccountRef != "" {
		scope += " / " + m.result.AccountRef
	}
	if m.origin != nil {
		scope = m.origin.Name + " · " + scope
	}
	var navRow string
	if m.back {
		var backW int
		navRow, m.navHits, backW = ofRenderNavDockWithBack(p, "‹ Server", scope, inner, 3, 2)
		m.hits = append(m.hits, terminalActionHit{3, 2, backW, "back-servers"})
	} else {
		navRow, m.navHits = ofRenderNavDock(p, ofViewModels, "", inner, 3, 2)
	}
	query := ofDimText(p, "搜索 ID / Provider / 能力 · 按 / 输入")
	if m.query != "" || m.editing {
		query = ofInk(p, "⌕ ", ofPink) + truncateInputTail(m.query, maxInt(1, inner-4))
		if m.editing {
			query += ofInk(p, "▏", ofPink)
		}
	}
	lines = append(lines, row(navRow), row(query), row(m.tabsLine(p, inner)), "")
	// Reserve 2 rows for top/bottom rounded card borders inside body viewport.
	cardRoom := maxInt(1, m.room-2)
	listOuterWidth, detailOuterWidth := inner, 0
	if width >= 100 && m.selection() != nil && m.overlay == "" {
		listOuterWidth = minInt(62, maxInt(40, inner/2))
		detailOuterWidth = inner - listOuterWidth - ofCardGap
	}
	listWidth := maxInt(16, listOuterWidth-4)
	infoWidth := maxInt(16, detailOuterWidth-4)
	if detailOuterWidth == 0 {
		infoWidth = maxInt(16, inner-4)
	}
	details := modelsBrowserDetails(p, m, m.selection(), infoWidth)
	if m.overlay != "" {
		details = modelsBrowserDetails(p, m, m.selection(), maxInt(16, inner-4))
		if m.overlay == "help" {
			details = modelsBrowserHelp(p, maxInt(16, inner-4), m.back)
		}
	}
	m.detailTotal = len(details)
	m.detailOffset = maxInt(0, minInt(m.detailOffset, len(details)-cardRoom))
	target := minInt(m.top, maxInt(0, len(m.visible)-1))
	if m.selected < target {
		target = m.selected
	}
	if m.selected >= m.fitEnd(p, target, listWidth, cardRoom) {
		// Anchor near the selection directly. End on a large catalog must not
		// repeatedly lay out every intervening page before painting a frame.
		target = m.selected
		for target > 0 && m.fitEnd(p, target-1, listWidth, cardRoom) > m.selected {
			target--
		}
	}
	if changed {
		m.motion.snap(target)
	} else if target != m.top {
		m.motion.move(target, maxInt(1, m.pageSize), now)
	}
	m.top = target
	at, _ := m.motion.position(now)
	at = maxInt(0, minInt(at, maxInt(0, len(m.visible)-1)))
	m.paintOffset = at
	end := m.fitEnd(p, at, listWidth, cardRoom)
	m.pageSize = maxInt(1, end-at)
	body := []string{}
	for index := at; index < end; index++ {
		item := m.itemLines(p, index, listWidth)
		for i, line := range item {
			if len(body) >= cardRoom {
				break
			}
			if i < len(item)-1 && m.overlay == "" {
				// Top header takes 5 rows + 1 row for card top border = row 7 (1-indexed)
				m.rowHits[7+len(body)] = index
			}
			body = append(body, line)
		}
	}
	if len(m.visible) == 0 {
		message := "没有匹配的模型 · Esc 清搜索 / Tab 切换能力"
		if len(m.items) == 0 {
			message = "当前范围没有缓存模型。"
		}
		body = []string{ofDimText(p, message)}
	}
	for len(body) < cardRoom {
		body = append(body, "")
	}
	detailSlice := make([]string, cardRoom)
	for i := 0; i < cardRoom; i++ {
		if m.detailOffset+i < len(details) {
			detailSlice[i] = details[m.detailOffset+i]
		}
	}
	var framed []string
	switch {
	case m.finder != nil && m.finder.open:
		finderLines := m.finder.render(p, inner, maxInt(10, m.room), 6)
		for len(finderLines) < m.room {
			finderLines = append(finderLines, "")
		}
		framed = finderLines[:m.room]
	case m.overlay != "":
		overlayTitle := "模型详情"
		if m.overlay == "help" {
			overlayTitle = "键位"
		}
		framed = ofCard(p, overlayTitle, detailSlice, inner, ofTonePink)
	case detailOuterWidth > 0:
		listTitle := fmt.Sprintf("模型目录, %d", len(m.visible))
		listCard := ofCardSpec{Title: listTitle, Tone: ofTonePink, Lines: func(int) []string { return body }}
		detailCard := ofCardSpec{Title: "模型详情", Tone: ofToneDim, Lines: func(int) []string { return detailSlice }}
		// Build side-by-side with exact listOuterWidth and detailOuterWidth
		lc := ofCardMeta(p, listCard.Title, "", body, listOuterWidth, listCard.Tone)
		dc := ofCardMeta(p, detailCard.Title, "", detailSlice, detailOuterWidth, detailCard.Tone)
		gap := strings.Repeat(" ", ofCardGap)
		framed = make([]string, len(lc))
		for i := range lc {
			framed[i] = ofPad(lc[i], listOuterWidth) + gap + ofPad(dc[i], detailOuterWidth)
		}
	default:
		listTitle := fmt.Sprintf("模型目录, %d", len(m.visible))
		framed = ofCard(p, listTitle, body, inner, ofTonePink)
	}
	for _, line := range framed {
		lines = append(lines, row(line))
	}
	notice := m.notice
	if notice == "" {
		notice = "Enter 详情 · y 复制 ID · 不启动模型，不改变默认选择"
	}
	if m.copying {
		notice = "正在复制所选模型 ID…"
		if terminalMotionEnabled() {
			notice = ofSpinner(p, int(now.UnixMilli()/120)) + " " + notice
		}
	}
	lines = append(lines, row(ofDimText(p, notice)))
	railAt, railRoom, railTotal := at, m.pageSize, len(m.visible)
	if m.overlay != "" {
		railAt, railRoom, railTotal = m.detailOffset, m.room, len(details)
	}
	lines = append(lines, row(terminalReportRail(p, railAt, railRoom, railTotal, inner)))
	keys := []terminalAction{{"Enter", "详情", "detail"}, {"/", "搜索", "search"}, {"Tab", "能力", "next-tab"}, {"y", "复制 ID", "copy"}, {"?", "键位", "help"}, {"q", "退出", "quit"}}
	if m.back {
		keys[len(keys)-1].label = "返回"
	}
	if m.finder != nil && m.finder.open {
		keys = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", ""}, {"Esc", "关闭菜单", "close-overlay"}}
	} else if m.overlay != "" {
		keys = []terminalAction{{"Esc", "返回列表", "close-overlay"}, {"y", "复制 ID", "copy"}, {"↑↓", "滚动", ""}, {"q", "返回列表", "close-overlay"}}
	}
	if m.editing {
		keys = []terminalAction{{"Enter", "确认", "commit-query"}, {"Ctrl+U", "清空", "clear-query"}, {"Esc", "取消", "cancel-query"}, {"Ctrl+C", "退出", "interrupt"}}
	}
	label := fmt.Sprintf("%d/%d", minInt(len(m.visible), m.selected+1), len(m.visible))
	if m.overlay != "" {
		label = lsPageLabel(m.detailOffset, m.room, len(details))
	}
	footer, hits := terminalActionBar(p, keys, label, inner, 3, height)
	m.hits = append(m.hits, hits...)
	lines = append(lines, row(footer))
	return lines
}

func (m *modelsBrowserModel) tabsLine(p pickerPalette, width int) string {
	size := 0
	for _, tab := range m.tabs {
		size += displayWidth(tab.label) + len(fmt.Sprint(tab.count)) + 7
	}
	if size > width {
		text := ofPill(p, fmt.Sprintf("‹ %s %d ›", m.tabs[m.tab].label, m.tabs[m.tab].count), ofPink)
		m.hits = append(m.hits, terminalActionHit{3, 4, minInt(width, ofSize(text)), "next-tab"})
		return text
	}
	x := 3
	parts := []string{}
	for index, tab := range m.tabs {
		label := fmt.Sprintf("%s %d", tab.label, tab.count)
		text := ofDimText(p, " "+label+" ")
		if index == m.tab {
			text = ofPill(p, label, ofPink)
		}
		parts = append(parts, text)
		m.hits = append(m.hits, terminalActionHit{x, 4, ofSize(text), fmt.Sprintf("tab:%d", index)})
		x += ofSize(text) + 2
	}
	return strings.Join(parts, "  ")
}

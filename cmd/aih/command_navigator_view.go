package main

import (
	"fmt"
	"strings"
	"time"
)

func (m *commandNavigatorModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits, m.rowHits = nil, map[int]string{}
	inner := maxInt(1, width-5)
	row := func(text string) string { return "  " + ofCut(text, inner) }
	if width < 28 || height < 10 {
		return []string{row("命令导航 · 请放大终端"), row("Esc 退出")}
	}
	entries := m.visible()
	selected := m.selection(entries)
	var entry *navigatorEntry
	if len(entries) > 0 {
		entry = entries[selected]
		m.location.selected = entry.key
	}
	bodyRoom := maxInt(4, height-8)
	cardRoom := maxInt(2, bodyRoom-2)
	room := maxInt(1, cardRoom/2)
	if room != m.listRoom {
		m.listRoom = room
		m.ensureSelection(entries, selected, now, true)
	}
	stats := []ofStat{{ofPink, fmt.Sprintf("%d 个命令", len(m.catalog.roots)-m.catalog.providers), false}, {ofDeep, fmt.Sprintf("%d Provider", m.catalog.providers), false}}
	lines := []string{row(ofTopBar(p, inner, "命令导航", stats))}
	breadcrumb := ofInk(p, "⌂", ofPink)
	m.hits = append(m.hits, terminalActionHit{3, 2, 1, "root"})
	if m.location.path != "" {
		tokens := strings.Fields(m.location.path)
		for i, token := range tokens {
			x := 3 + ofSize(breadcrumb) + 3
			breadcrumb += ofDimText(p, " › ") + ofInk(p, token, ofText)
			if x <= width-3 {
				m.hits = append(m.hits, terminalActionHit{x, 2, minInt(displayWidth(token), width-2-x), "path:" + strings.Join(tokens[:i+1], " ")})
			}
		}
	} else {
		breadcrumb += ofDimText(p, "  浏览命令，进入视图后可返回这里")
	}
	lines = append(lines, row(breadcrumb))
	query := truncateInputTail(m.location.query, maxInt(1, inner-5))
	if query == "" {
		query = ofDimText(p, fmt.Sprintf("搜索命令与说明 · %d 条固定路径", len(m.catalog.ordered)))
	}
	lines = append(lines, row(ofInk(p, "⌕ ", ofPink)+query+ofInk(p, "▏", ofPink)))
	x, groups := 3, []string{}
	for i, title := range []string{"全部", "常用", "Provider"} {
		text := ofDimText(p, " "+title+" ")
		if i == m.location.group && m.location.path == "" {
			text = ofPill(p, title, ofPink)
		}
		groups = append(groups, text)
		m.hits = append(m.hits, terminalActionHit{x, 4, ofSize(text), fmt.Sprintf("group:%d", i)})
		x += ofSize(text) + 2
	}
	lines = append(lines, row(strings.Join(groups, "  ")), "")
	listOuterW, detailOuterW := inner, 0
	if width >= 100 && !m.detail && !m.help {
		listOuterW = minInt(54, maxInt(40, inner*2/5+4))
		detailOuterW = inner - listOuterW - ofCardGap
	}
	listWidth := maxInt(16, listOuterW-4)
	detailWidth := maxInt(16, inner-4)
	if detailOuterW > 0 {
		detailWidth = maxInt(16, detailOuterW-4)
	}
	details := navigatorEntryDetails(p, m, entry, detailWidth)
	if m.detail || m.help {
		details = navigatorEntryDetails(p, m, entry, maxInt(16, inner-4))
		if m.help {
			details = navigatorKeyDetails(p, maxInt(16, inner-4))
		}
	}
	m.detailRoom, m.detailTotal = cardRoom, len(details)
	m.detailOffset = maxInt(0, minInt(m.detailOffset, len(details)-cardRoom))
	at, _ := m.motion.position(now)
	at = maxInt(0, minInt(at, len(entries)-room))
	m.paintOffset = at
	list := make([]string, cardRoom)
	for index := 0; index < room && at+index < len(entries); index++ {
		candidate := entries[at+index]
		label := candidate.key
		if m.location.path != "" && m.location.query == "" {
			label = strings.TrimPrefix(label, m.location.path+" ")
		}
		sel := candidate.key == m.location.selected
		name := ofInk(p, label, ofText)
		if sel {
			name = ofBold(p, name)
		}
		kind, tone := "用法", ofDim
		if len(m.catalog.children[candidate.key]) > 0 {
			kind = "›"
		} else if action := navigatorEntryAction(candidate); len(action.args) > 0 {
			kind, tone = "打开", ofPink
		}
		line := ofEnds(ofCursor(p, sel)+name, ofInk(p, kind, tone), listWidth)
		list[index*2] = ofPick(sel, line)
		list[index*2+1] = ofPick(sel, "  "+ofDimText(p, ofCut(lsCleanLine(candidate.doc.Description), maxInt(1, listWidth-2))))
		m.rowHits[7+index*2], m.rowHits[8+index*2] = candidate.key, candidate.key
	}
	if len(entries) == 0 {
		list[0] = ofDimText(p, "没有匹配的命令 · Esc 清空")
	}
	detailSlice := make([]string, cardRoom)
	for i := 0; i < cardRoom; i++ {
		if m.detailOffset+i < len(details) {
			detailSlice[i] = details[m.detailOffset+i]
		}
	}
	var framed []string
	switch {
	case m.help:
		framed = ofCard(p, "命令导航键位", detailSlice, inner, ofTonePink)
	case m.detail:
		framed = ofCard(p, "命令用法与示例", detailSlice, inner, ofTonePink)
	case detailOuterW > 0:
		lc := ofCardMeta(p, fmt.Sprintf("命令列表, %d", len(entries)), "", list, listOuterW, ofTonePink)
		dc := ofCardMeta(p, "命令用法与示例", "", detailSlice, detailOuterW, ofToneDim)
		gap := strings.Repeat(" ", ofCardGap)
		framed = make([]string, len(lc))
		for i := range lc {
			framed[i] = ofPad(lc[i], listOuterW) + gap + ofPad(dc[i], detailOuterW)
		}
	default:
		framed = ofCard(p, fmt.Sprintf("命令列表, %d", len(entries)), list, inner, ofTonePink)
	}
	for _, line := range framed {
		lines = append(lines, row(line))
	}
	notice := m.notice
	if notice == "" {
		notice = "Enter 展开或打开 · → 查看用法 · 输入仅用于筛选，不作为命令执行"
	}
	lines = append(lines, row(ofDimText(p, notice)))
	railOffset, railRoom, railTotal := at, room, len(entries)
	if m.detail || m.help {
		railOffset, railRoom, railTotal = m.detailOffset, bodyRoom, len(details)
	}
	lines = append(lines, row(terminalReportRail(p, railOffset, railRoom, railTotal, inner)))
	enterLabel := "用法"
	if entry != nil {
		if len(m.catalog.children[entry.key]) > 0 {
			enterLabel = "展开"
		} else if len(navigatorEntryAction(entry).args) > 0 {
			enterLabel = "打开"
		}
	}
	actions := []terminalAction{{"Enter", enterLabel, "enter"}, {"Tab", "分组", "group"}, {"↑↓", "选择", ""}, {"→", "用法", "detail"}, {"Ctrl+Y", "复制", "copy"}, {"?", "键位", "help"}, {"Esc", "返回", "back"}}
	if entry != nil && len(m.catalog.children[entry.key]) > 0 && len(navigatorEntryAction(entry).args) > 0 {
		actions = append(actions[:1], append([]terminalAction{{"Ctrl+O", "默认视图", "open"}}, actions[1:]...)...)
	}
	if m.detail || m.help {
		actions = []terminalAction{{"Esc", "返回列表", "back"}, {"↑↓ / PgUpDn", "滚动", ""}, {"Ctrl+Y", "复制入口", "copy"}, {"Ctrl+C", "退出", "quit"}}
	}
	label := fmt.Sprintf("%d/%d", minInt(len(entries), selected+1), len(entries))
	footer, hits := terminalActionBar(p, actions, label, inner, 3, height)
	m.hits = append(m.hits, hits...)
	lines = append(lines, row(footer))
	return lines
}

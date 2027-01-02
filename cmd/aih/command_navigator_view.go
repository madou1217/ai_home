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
	bodyRoom := height - 8
	room := maxInt(1, bodyRoom/2)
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
	listWidth, detailWidth := inner, inner
	if width >= 100 {
		listWidth = minInt(50, maxInt(36, inner*2/5))
		detailWidth = inner - listWidth - 4
	}
	details := navigatorEntryDetails(p, m, entry, detailWidth)
	if m.detail || m.help {
		details = navigatorEntryDetails(p, m, entry, inner)
		if m.help {
			details = navigatorKeyDetails(p, inner)
		}
	}
	m.detailRoom, m.detailTotal = bodyRoom, len(details)
	m.detailOffset = maxInt(0, minInt(m.detailOffset, len(details)-bodyRoom))
	at, _ := m.motion.position(now)
	at = maxInt(0, minInt(at, len(entries)-room))
	m.paintOffset = at
	list := make([]string, bodyRoom)
	for index := 0; index < room && at+index < len(entries); index++ {
		candidate := entries[at+index]
		label := candidate.key
		if m.location.path != "" && m.location.query == "" {
			label = strings.TrimPrefix(label, m.location.path+" ")
		}
		mark, name := "  ", ofInk(p, label, ofText)
		if candidate.key == m.location.selected {
			mark, name = ofInk(p, "› ", ofPink), ofBold(p, name)
		}
		kind, tone := "用法", ofDim
		if len(m.catalog.children[candidate.key]) > 0 {
			kind = "›"
		} else if action := navigatorEntryAction(candidate); len(action.args) > 0 {
			kind, tone = "打开", ofPink
		}
		line := ofEnds(mark+name, ofInk(p, kind, tone), listWidth)
		if candidate.key == m.location.selected && p.selectedRowBG() != "" {
			line = cliKeepBG(ofPad(line, listWidth), p.selectedRowBG())
			line = p.selectedRowBG() + line + "\x1b[0m"
		}
		list[index*2] = line
		list[index*2+1] = "  " + ofDimText(p, ofCut(lsCleanLine(candidate.doc.Description), maxInt(1, listWidth-2)))
		m.rowHits[6+index*2], m.rowHits[7+index*2] = candidate.key, candidate.key
	}
	if len(entries) == 0 {
		list[0] = ofDimText(p, "没有匹配的命令 · Esc 清空")
	}
	for i := 0; i < bodyRoom; i++ {
		line := list[i]
		if m.detail || m.help {
			line = ""
			if m.detailOffset+i < len(details) {
				line = details[m.detailOffset+i]
			}
		} else if width >= 100 {
			right := ""
			if m.detailOffset+i < len(details) {
				right = details[m.detailOffset+i]
			}
			line = ofPad(line, listWidth) + "  " + ofDimText(p, "│") + " " + right
		}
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

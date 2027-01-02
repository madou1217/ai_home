package main

import (
	"fmt"
	"strings"
	"time"
)

func (m *doctorScreenModel) draw(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits, m.navHits, m.rowHits = nil, nil, map[int]string{}
	inner := maxInt(1, width-5)
	row := func(text string) string { return "  " + ofCut(text, inner) }
	if width < 28 || height < 10 {
		return []string{row("Doctor · 请放大终端窗口"), row("q / Ctrl+C 退出")}
	}
	pass, warn, fail, complete := m.counts()
	stats := []ofStat{{ofGood, fmt.Sprintf("%d 通过", pass), false}, {ofWarn, fmt.Sprintf("%d 留意", warn), false}, {ofBad, fmt.Sprintf("%d 失败", fail), false}}
	state := "准备检查"
	if m.total > 0 {
		state = fmt.Sprintf("%d / %d 项已检查", complete, m.total)
	}
	if m.done {
		state = fmt.Sprintf("检查结束 · %d 项 · %s", complete, doctorElapsed(m.finished.Sub(m.started)))
	} else {
		mark := ofInk(p, "◌", ofPink)
		if terminalMotionEnabled() {
			mark = ofSpinner(p, m.frame)
		}
		state = mark + " " + state + " · " + doctorElapsed(now.Sub(m.started))
	}
	// OpenFactory 风格状态块条（直观映射每项体检状态：通过/留意/失败/进行中）
	blockTones := make([]ofTone, 0, len(m.checks))
	for _, ch := range m.checks {
		if ch.result == nil {
			blockTones = append(blockTones, ofToneDim)
			continue
		}
		switch ch.result.Status {
		case "fail":
			blockTones = append(blockTones, ofToneBad)
		case "warn":
			blockTones = append(blockTones, ofToneWarn)
		default:
			blockTones = append(blockTones, ofToneGood)
		}
	}
	statusBar := ofBlocks(p, blockTones, minInt(inner, 64))
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewDoctor, "", inner, 3, 2)
	m.navHits = navHits
	lines := []string{
		row(ofTopBar(p, inner, "Doctor", stats)),
		row(navLine),
		row(ruleLine),
		row(ofEnds(ofHeroInk(p, "环境诊断")+"  "+ofDimText(p, state), statusBar, inner)),
	}
	tabY := len(lines) + 1
	var tabs string
	if m.editing {
		tabs = ofEnds(ofInk(p, "⌕ ", ofPink)+truncateInputTail(m.query, maxInt(1, inner-24))+ofInk(p, "▏", ofPink), ofWhisperText(p, "Enter 保留 · Esc 清空"), inner)
	} else {
		qBadge := ""
		if m.query != "" {
			qBadge = ofDimText(p, "⌕ ") + ofHeroInk(p, ofCut(m.query, 20))
		}
		railW := inner - ofSize(qBadge)
		if qBadge != "" {
			railW -= 2
		}
		railItems := []ofTabItem{
			{Label: "全部", Count: fmt.Sprint(len(m.checks)), HasCount: true},
			{Label: "需留意", Count: fmt.Sprint(warn + fail), HasCount: true},
			{Label: "通过", Count: fmt.Sprint(pass), HasCount: true},
		}
		railStr, railHits := ofRenderTabRail(p, railItems, m.tab, railW, 3, tabY, "tab")
		m.hits = append(m.hits, railHits...)
		tabs = ofEnds(railStr, qBadge, inner)
	}
	lines = append(lines, row(tabs))
	room := maxInt(2, height-len(lines)-5) // reserve 2 rows for card borders + 3 rows for note/blank/footer
	visible := m.visible()
	selected := m.selection(visible)
	if len(visible) > 0 {
		m.selected = m.checks[visible[selected]].id
	}
	listOuterW := inner
	detailOuterW := 0
	if width >= 100 && !m.help {
		listOuterW = 38
		detailOuterW = inner - listOuterW - ofCardGap
	}
	listWidth := maxInt(16, listOuterW-4)
	m.listRoom = room
	start := maxInt(0, selected-room+1)
	start = minInt(start, maxInt(0, len(visible)-room))
	list := make([]string, room)
	for line := 0; line < room && start+line < len(visible); line++ {
		check := m.checks[visible[start+line]]
		mark, tone := doctorCheckSign(check, m.frame, p)
		label := doctorCheckLabel(check)
		sel := check.id == m.selected
		if sel {
			label = ofBold(p, label)
		}
		text := ofCursor(p, sel) + mark + " " + ofInk(p, label, tone)
		if m.query != "" {
			text = terminalHighlight(text, m.query, p)
		}
		list[line] = ofPick(sel, ofCut(text, listWidth))
		m.rowHits[len(lines)+2+line] = check.id
	}
	if len(visible) == 0 {
		msg := "此状态暂无检查项"
		if m.query != "" {
			msg = "没有匹配的检查项"
		}
		list[0] = ofDimText(p, ofCut(msg, listWidth))
	}
	var detail []string
	detailTone := ofToneDim
	if m.help {
		detail = doctorScreenKeys(maxInt(16, inner-4))
		detailTone = ofTonePink
	} else if len(visible) > 0 {
		selCheck := m.checks[visible[selected]]
		if selCheck.result != nil {
			switch selCheck.result.Status {
			case "fail":
				detailTone = ofToneBad
			case "warn":
				detailTone = ofToneWarn
			default:
				detailTone = ofToneGood
			}
		}
		detailWidth := maxInt(16, inner-4)
		if detailOuterW > 0 {
			detailWidth = maxInt(16, detailOuterW-4)
		}
		detail = doctorScreenDetail(p, selCheck, detailWidth, now)
	}
	m.detailRoom, m.detailTotal = room, len(detail)
	m.detailOffset = maxInt(0, minInt(m.detailOffset, len(detail)-room))
	detailSlice := make([]string, room)
	for i := 0; i < room; i++ {
		if i+m.detailOffset < len(detail) {
			detailSlice[i] = detail[i+m.detailOffset]
		}
	}
	var framed []string
	switch {
	case m.finder != nil && m.finder.open:
		finderLines := m.finder.render(p, inner, maxInt(10, room+2), 5)
		for len(finderLines) < room+2 {
			finderLines = append(finderLines, "")
		}
		framed = finderLines[:room+2]
	case m.help:
		framed = ofCard(p, "诊断键位", detailSlice, inner, ofTonePink)
	case width < 100 && m.detail:
		framed = ofCard(p, "检查详情与建议", detailSlice, inner, detailTone)
	case detailOuterW > 0:
		lc := ofCardMeta(p, fmt.Sprintf("诊断项, %d", len(visible)), "", list, listOuterW, ofTonePink)
		dc := ofCardMeta(p, "检查详情与建议", "", detailSlice, detailOuterW, detailTone)
		gap := strings.Repeat(" ", ofCardGap)
		framed = make([]string, len(lc))
		for i := range lc {
			framed[i] = ofPad(lc[i], listOuterW) + gap + ofPad(dc[i], detailOuterW)
		}
	default:
		framed = ofCard(p, fmt.Sprintf("诊断项, %d", len(visible)), list, inner, ofTonePink)
	}
	for _, line := range framed {
		lines = append(lines, row(line))
	}
	note := "只读诊断 · 不自动修复"
	if !m.done {
		if m.follow {
			note += " · 跟随当前检查"
		} else {
			note += " · f 跟随"
		}
	} else if len(visible) > 0 && width < 100 && !m.detail {
		if result := m.checks[visible[selected]].result; result != nil {
			note = result.Summary
		}
	}
	lines = append(lines, row(ofDimText(p, lsCleanLine(note))), "")
	quitLabel := "退出"
	if !m.done {
		quitLabel = "取消检查"
	}
	actions := []terminalAction{{"Tab", "状态", "tab"}, {"↑↓", "选择", ""}, {"Enter", "详情", "detail"}, {"/", "筛选", "search"}, {"?", "键位", "help"}, {"q", quitLabel, "quit"}}
	if m.done {
		actions = append(actions[:len(actions)-1], terminalAction{"r", "重检", "rerun"}, actions[len(actions)-1])
	}
	if m.finder != nil && m.finder.open {
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", ""}, {"Esc", "关闭菜单", "back"}}
	} else if m.editing {
		actions = []terminalAction{{"Enter", "保留", "commit-query"}, {"Esc", "清空", "clear"}, {"Ctrl+C", "取消", "quit"}}
	} else if m.help || width < 100 && m.detail {
		actions = []terminalAction{{"Esc", "返回", "back"}, {"PgUp/Dn", "滚动详情", ""}, {"q", quitLabel, "quit"}}
	}
	label := ""
	if len(visible) > 0 {
		label = fmt.Sprintf("%d/%d", selected+1, len(visible))
	}
	footer, hits := terminalActionBar(p, actions, label, inner, 3, height)
	m.hits = append(m.hits, hits...)
	lines = append(lines, row(footer))
	return lines
}

func doctorElapsed(elapsed time.Duration) string {
	if elapsed < time.Second {
		return fmt.Sprintf("%dms", elapsed.Milliseconds())
	}
	return elapsed.Round(100 * time.Millisecond).String()
}

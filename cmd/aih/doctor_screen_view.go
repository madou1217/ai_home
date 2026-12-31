package main

import (
	"fmt"
	"strings"
	"time"
)

func (m *doctorScreenModel) draw(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits, m.rowHits = nil, map[int]string{}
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
	lines := []string{row(ofTopBar(p, inner, "Doctor", stats)), row(state)}
	tabParts := []string{}
	x := 3
	for i, title := range []string{"全部", "需留意", "通过"} {
		text := " " + title + " "
		if i == m.tab {
			text = ofPill(p, title, ofPink)
		} else {
			text = ofDimText(p, text)
		}
		if !m.editing {
			m.hits = append(m.hits, terminalActionHit{x, 3, ofSize(text), fmt.Sprintf("tab-%d", i)})
		}
		tabParts = append(tabParts, text)
		x += ofSize(text) + 2
	}
	tabs := strings.Join(tabParts, "  ")
	if m.editing {
		tabs = ofInk(p, "⌕ ", ofPink) + truncateInputTail(m.query, maxInt(1, inner-4)) + ofInk(p, "▏", ofPink)
	} else if m.query != "" {
		tabs += "  " + ofDimText(p, "⌕ "+m.query)
	}
	lines = append(lines, row(tabs), "")
	room := height - 7
	visible := m.visible()
	selected := m.selection(visible)
	if len(visible) > 0 {
		m.selected = m.checks[visible[selected]].id
	}
	listWidth := inner
	if width >= 100 {
		listWidth = 34
	}
	m.listRoom = room
	start := maxInt(0, selected-room+1)
	start = minInt(start, maxInt(0, len(visible)-room))
	list := make([]string, room)
	for line := 0; line < room && start+line < len(visible); line++ {
		check := m.checks[visible[start+line]]
		mark, tone := doctorCheckSign(check, m.frame, p)
		label := doctorCheckLabel(check)
		if check.id == m.selected {
			label = ofBold(p, label)
			mark = ofInk(p, "›", ofPink) + " " + mark
		} else {
			mark = "  " + mark
		}
		text := mark + " " + ofInk(p, label, tone)
		if m.query != "" {
			text = terminalHighlight(text, m.query, p)
		}
		list[line] = ofCut(text, listWidth)
		m.rowHits[5+line] = check.id
	}
	if len(visible) == 0 {
		msg := "此状态暂无检查项"
		if m.query != "" {
			msg = "没有匹配的检查项"
		}
		list[0] = ofDimText(p, ofCut(msg, listWidth))
	}
	var detail []string
	if m.help {
		detail = doctorScreenKeys(inner)
	} else if len(visible) > 0 {
		detailWidth := inner
		if width >= 100 {
			detailWidth = inner - listWidth - 4
		}
		detail = doctorScreenDetail(p, m.checks[visible[selected]], detailWidth, now)
	}
	m.detailRoom, m.detailTotal = room, len(detail)
	m.detailOffset = maxInt(0, minInt(m.detailOffset, len(detail)-room))
	for i := 0; i < room; i++ {
		line := list[i]
		if m.help || width < 100 && m.detail {
			line = ""
			if i+m.detailOffset < len(detail) {
				line = detail[i+m.detailOffset]
			}
		} else if width >= 100 {
			right := ""
			if i+m.detailOffset < len(detail) {
				right = detail[i+m.detailOffset]
			}
			line = ofPad(list[i], listWidth) + "  " + ofDimText(p, "│") + " " + right
		}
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
	if m.editing {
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

package main

import (
	"fmt"
	"strings"
	"time"
)

func (m *terminalReportModel) frame(now time.Time) []string {
	p := newPickerPalette()
	width, height := m.width, m.height
	m.hits = nil
	if width < 24 || height < 6 {
		hint := "q / Esc 退出"
		if m.backLabel != "" {
			hint = "q / Esc 返回"
		}
		return []string{"  " + ofCut("请放大终端窗口", maxInt(1, width-3)), "  " + ofCut(hint, maxInt(1, width-3))}
	}
	inner := ofLayoutAvailWidth(width)
	header := m.header
	if strings.TrimSpace(stripANSI(header)) == "" {
		header = "  " + ofTopBar(p, inner, "报告", nil)
	}
	contextStartX := 3
	contextWidth := inner
	if m.backLabel != "" {
		backW := displayWidth("‹ " + m.backLabel)
		contextStartX += backW + 2
		contextWidth = maxInt(1, inner-backW-2)
	}
	var context string
	if m.query != "" || m.editing {
		count := "没有匹配"
		if len(m.matches) > 0 {
			count = fmt.Sprintf("%d/%d 处", m.match+1, len(m.matches))
		}
		query := truncateInputTail(m.query, maxInt(1, contextWidth-displayWidth(count)-8))
		context = ofInk(p, "⌕ ", ofPink) + query
		if m.editing {
			context += ofInk(p, "▏", ofPink)
		}
		context = ofEnds(context, ofDimText(p, count), contextWidth)
	} else if m.help {
		context = ofDimText(p, "快捷键 · ↑↓ 滚动 · Esc 返回报告")
	} else if len(m.sections) > 0 {
		var secHits []terminalActionHit
		context, secHits = renderReportSectionTabs(p, m, contextWidth, contextStartX, 2)
		m.hits = append(m.hits, secHits...)
	} else {
		context = ofDimText(p, "分节  ") + ofInk(p, ofCut(m.currentSection(), maxInt(1, contextWidth-7)), ofText)
	}
	if m.backLabel != "" {
		back := ofInk(p, "‹ "+m.backLabel, ofPink)
		context = back + "  " + ofCut(context, maxInt(0, inner-displayWidth(back)-2))
		m.hits = append([]terminalActionHit{{3, 2, displayWidth(back), "back"}}, m.hits...)
	}
	lines := []string{header, "  " + context}
	at, _ := m.motion.position(now)
	at = m.clamp(at)
	body := m.lines
	if m.help {
		body = terminalReportKeys(p, inner, m.backLabel)
		m.helpTotal = len(body)
		m.helpOffset = maxInt(0, minInt(m.helpOffset, len(body)-m.room))
		at = m.helpOffset
	}
	m.paintOffset = at
	for i := 0; i < m.room; i++ {
		line := ""
		if at+i < len(body) {
			line = body[at+i]
			if !m.help && m.query != "" {
				for _, piece := range m.matchPieces[at+i] {
					line = terminalHighlight(line, piece, p)
				}
				if len(m.matches) > 0 && at+i == m.matches[m.match] && strings.HasPrefix(line, "  ") {
					line = ofInk(p, "› ", ofPink) + line[2:]
				}
			} else if !m.help && m.sectionCursor >= 0 && m.sectionCursor < len(m.sections) &&
				at+i == m.sections[m.sectionCursor].line && strings.HasPrefix(line, "  ") {
				line = ofInk(p, "› ", ofPink) + line[2:]
			}
		}
		lines = append(lines, line)
	}
	lines = append(lines, "  "+terminalReportRail(p, at, m.room, len(body), inner))
	keys := []terminalAction{
		{"Tab", "分节", "next-section"}, {"/", "搜索", "search"},
		{"←", "上页", "prev-page"}, {"→", "下页", "next-page"}, {"?", "键位", "help"}, {"q", "退出", "quit"},
	}
	if m.query != "" && !m.editing {
		keys = []terminalAction{{"n", "下处", "next-match"}, {"N", "上处", "prev-match"}, {"/", "搜索", "search"}, {"Esc", "清空", "clear"}, {"q", "退出", "quit"}}
	}
	if m.editing {
		keys = []terminalAction{{"Enter", "定位", "commit-query"}, {"Ctrl+U", "清空", "clear"}, {"Esc", "取消", "cancel-query"}, {"Ctrl+C", "退出", "interrupt"}}
	}
	if m.help {
		keys = []terminalAction{{"? / Esc", "返回报告", "help"}, {"q", "退出", "quit"}}
	}
	if m.backLabel != "" {
		for i := range keys {
			if keys[i].action == "quit" {
				keys[i].label, keys[i].action = "返回", "back"
			}
		}
	}
	label := lsPageLabel(at, m.room, len(body))
	if m.query == "" && len(body) > 0 && inner >= 52 {
		label = fmt.Sprintf("%d–%d / %d  %s", at+1, minInt(at+m.room, len(body)), len(body), label)
	}
	footer, hits := terminalActionBar(p, keys, label, inner, 3, height)
	m.hits = append(m.hits, hits...)
	lines = append(lines, "  "+footer)
	return lines
}

func terminalReportRail(p pickerPalette, offset, room, total, width int) string {
	if total <= room {
		return ofDimText(p, strings.Repeat("─", width))
	}
	thumb := maxInt(1, width*room/maxInt(1, total))
	start := (width - thumb) * offset / maxInt(1, total-room)
	return ofDimText(p, strings.Repeat("─", start)) +
		ofInk(p, strings.Repeat("━", thumb), ofPink) +
		ofDimText(p, strings.Repeat("─", maxInt(0, width-start-thumb)))
}

func terminalReportKeys(p pickerPalette, width int, backLabel string) []string {
	items := [][2]string{
		{"/", "搜索报告；支持中文、空格与粘贴"},
		{"Enter", "保留搜索，定位第一处匹配"},
		{"n / N", "下一处 / 上一处匹配，首尾循环"},
		{"Tab / Shift+Tab", "下一节 / 上一节，首尾循环"},
		{"↑↓ / j k", "逐行滚动"},
		{"←→ / PageUp PageDown", "翻页；Home / End 到顶 / 到底"},
		{"鼠标", "滚轮滚动；点击底栏或位置细线导航"},
		{"Esc", "清空搜索、关闭键位；再次按退出"},
		{"q / Ctrl+C", "关闭报告；完整结果保留在滚动缓冲区"},
	}
	if backLabel != "" {
		items[len(items)-1] = [2]string{"q / Esc", "返回 " + backLabel + " 选择页；Ctrl+C 退出整个命令"}
	}
	lines := []string{"  " + ofBold(p, "报告导航"), ""}
	for _, item := range items {
		text := ofInk(p, item[0], ofText) + "  " + ofDimText(p, item[1])
		for _, line := range terminalWordWrap(stripANSI(text), width) {
			lines = append(lines, "  "+line)
		}
	}
	return lines
}

func reportSectionTabLabel(title string) string {
	clean := strings.TrimSpace(stripANSI(title))
	if idx := strings.IndexAny(clean, ",，"); idx > 0 {
		clean = strings.TrimSpace(clean[:idx])
	}
	if clean == "" {
		return "分节"
	}
	return clean
}

// renderReportSectionTabs 渲染紧凑可点击的宋瓷行内分节导航栏，避免「分节  概览」孤立占位。
func renderReportSectionTabs(p pickerPalette, m *terminalReportModel, width, startX, y int) (string, []terminalActionHit) {
	type tabItem struct {
		label  string
		action string
		active bool
	}
	activeIdx := m.activeSectionIndex()
	items := make([]tabItem, 0, len(m.sections)+1)
	items = append(items, tabItem{label: "概览", action: "section:overview", active: activeIdx < 0})
	for i, sec := range m.sections {
		items = append(items, tabItem{
			label:  reportSectionTabLabel(sec.title),
			action: fmt.Sprintf("section:%d", i),
			active: activeIdx == i,
		})
	}
	activePos := 0
	for i, item := range items {
		if item.active {
			activePos = i
			break
		}
	}

	prefixPlain := "分节  "
	prefixW := displayWidth(prefixPlain)
	if width < prefixW+16 {
		label := ofCut(items[activePos].label, maxInt(1, width-prefixW))
		return ofDimText(p, prefixPlain) + ofInk(p, label, ofText), []terminalActionHit{{startX, y, width, "next-section"}}
	}

	renderTab := func(item tabItem) (string, int) {
		if item.active {
			s := ofPill(p, item.label, ofPink)
			return s, ofSize(s)
		}
		return ofDimText(p, item.label), displayWidth(item.label)
	}

	hintText := "Tab 切换"
	hintW := displayWidth(hintText)
	rendered := make([]string, len(items))
	widths := make([]int, len(items))
	totalTabsW := 0
	for i, item := range items {
		rendered[i], widths[i] = renderTab(item)
		if i > 0 {
			totalTabsW += 2
		}
		totalTabsW += widths[i]
	}

	availForTabs := width - prefixW
	showHint := prefixW+totalTabsW+3+hintW <= width
	if showHint {
		availForTabs = width - prefixW - hintW - 3
	}

	// 放不下全部分节时，以当前分节为中心选取可见窗口，绝不截断溢出。
	lo, hi := 0, len(items)
	if totalTabsW > availForTabs {
		lo, hi = activePos, activePos+1
		used := widths[activePos]
		// 为两侧可能出现的 ‹ / › 指示符预留 4 列。
		budget := maxInt(widths[activePos], availForTabs-4)
		for {
			expanded := false
			if hi < len(items) && used+2+widths[hi] <= budget {
				used += 2 + widths[hi]
				hi++
				expanded = true
			}
			if lo > 0 && used+2+widths[lo-1] <= budget {
				lo--
				used += 2 + widths[lo]
				expanded = true
			}
			if !expanded {
				break
			}
		}
	}

	var b strings.Builder
	b.WriteString(ofDimText(p, prefixPlain))
	cursorX := startX + prefixW
	hits := make([]terminalActionHit, 0, hi-lo+2)
	if lo > 0 {
		b.WriteString(ofWhisperText(p, "‹ "))
		cursorX += 2
	}
	for i := lo; i < hi; i++ {
		if i > lo {
			b.WriteString("  ")
			cursorX += 2
		}
		b.WriteString(rendered[i])
		hits = append(hits, terminalActionHit{x: cursorX, y: y, width: widths[i], action: items[i].action})
		cursorX += widths[i]
	}
	if hi < len(items) {
		b.WriteString(ofWhisperText(p, " ›"))
	}
	left := b.String()
	if showHint {
		return ofEnds(left, ofWhisperText(p, hintText), width), hits
	}
	return left, hits
}

package main

import (
	"fmt"
)

// server_browser_view.go：OpenFactory 双栏卡片风格 Server 选择器。
// 选中 Server 卡片以完整品牌圆角边框高亮（严禁左侧粗竖条），宽屏双列排布、窄屏单列排布。

func buildServerBrowserFrame(m *serverBrowserModel, view serverBrowserView, width, height int) []string {
	p := newPickerPalette()
	inner := maxInt(1, width-5)
	row := func(text string) string { return "  " + ofPad(ofCut(text, inner), inner) }
	m.hits = nil
	m.navHits = nil
	if width < 24 || height < 8 {
		return []string{row("请放大终端窗口"), row("q 退出")}
	}
	entries := m.filtered()
	m.selected = maxInt(0, minInt(m.selected, len(entries)-1))

	stats := []ofStat{
		{dot: ofPink, words: fmt.Sprintf("%d 个连接", len(entries))},
		{dot: ofDim, words: view.scope},
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewServers, "", inner, 3, 2)
	m.navHits = navHits
	lines := []string{
		row(ofTopBar(p, inner, "Server", stats)),
		row(navLine),
		row(ruleLine),
		row(ofEnds(ofHeroInk(p, "选择 Server"), ofPill(p, view.content, ofPink), inner)),
	}
	query := ofDimText(p, "↑↓ / Tab 选择 · Enter / 点击卡片查看 · / 筛选")
	if m.editing {
		query = ofInk(p, "❯ ", ofPink) + truncateInputTail(m.query, maxInt(1, inner-3)) + ofInk(p, "▏", ofPink)
	} else if m.query != "" {
		query = ofDimText(p, "筛选 ") + ofBold(p, m.query)
	}
	lines = append(lines, row(query), "")
	footerRows := 3
	if height < 14 {
		lines = []string{lines[0], lines[3], row(query)}
		footerRows = 2
	}

	bodyRoom := maxInt(5, height-len(lines)-footerRows)
	// 每张卡片占 5 行 + 1 行间距 = 6 行；宽屏双列每行 2 张卡片
	cols := 1
	if inner >= ofGridMinTwoCols && len(entries) > 1 {
		cols = 2
	}
	rowsPerPage := maxInt(1, (bodyRoom+1)/6)
	m.pageSize = rowsPerPage * cols
	start := m.selected / m.pageSize * m.pageSize
	end := minInt(len(entries), start+m.pageSize)
	halfW := (inner - ofCardGap) / 2

	makeCard := func(entry serverBrowserEntry, selected bool) ofCardSpec {
		badge := ""
		if entry.local {
			badge = ofPill(p, "LOCAL", ofGood)
		} else if entry.active {
			badge = ofPill(p, "★ 默认", ofPink)
		}
		endpoint := lsCleanLine(entry.endpoint)
		if entry.local {
			endpoint = view.localEndpoint
		}
		return ofCardSpec{
			Selected: selected,
			Tone:     ofToneDim,
			Lines: func(w int) []string {
				icon := ofInk(p, "⬡", ofDeep)
				if entry.local {
					icon = ofInk(p, "◆", ofGood)
				}
				name := ofCut(lsCleanLine(entry.name), maxInt(6, w-ofSize(badge)-6))
				if selected {
					name = ofBold(p, name)
				}
				line1 := ofEnds(ofCursor(p, selected)+icon+" "+name, badge, w)
				line2 := "  " + ofDimText(p, ofCut(endpoint, maxInt(6, w-2)))
				var statusLine string
				switch {
				case entry.local:
					statusLine = "  " + ofInk(p, "● 本机直读", ofGood) + "  " + ofDimText(p, "Enter 查看"+view.content)
				case entry.keyConfigured:
					statusLine = "  " + ofInk(p, "● 已配置管理密钥", ofGood) + "  " + ofDimText(p, entry.id)
				default:
					statusLine = "  " + ofInk(p, "○ 未配置管理密钥", ofWarn) + "  " + ofDimText(p, entry.id)
				}
				return []string{line1, line2, ofCut(statusLine, w)}
			},
		}
	}

	if m.finder != nil && m.finder.open {
		for _, fl := range m.finder.render(p, inner, maxInt(10, bodyRoom), len(lines)+1) {
			lines = append(lines, row(fl))
		}
	} else if len(entries) == 0 {
		for _, cl := range ofCard(p, "", []string{ofDimText(p, "没有匹配的 Server · Esc 清空筛选")}, inner, ofToneDim) {
			lines = append(lines, row(cl))
		}
	} else {
		for i := start; i < end; i += cols {
			if i > start {
				lines = append(lines, "")
			}
			cardY := len(lines) + 1
			if cols == 2 && i+1 < end {
				c1 := makeCard(entries[i], i == m.selected)
				c2 := makeCard(entries[i+1], i+1 == m.selected)
				rendered := ofBeside(p, inner, c1, c2)
				for _, r := range rendered {
					lines = append(lines, row(r))
				}
				m.hits = append(m.hits,
					serverBrowserHit{x: 3, y: cardY, width: halfW, height: len(rendered), index: i},
					serverBrowserHit{x: 3 + halfW + ofCardGap, y: cardY, width: inner - halfW - ofCardGap, height: len(rendered), index: i + 1},
				)
			} else {
				c1 := makeCard(entries[i], i == m.selected)
				cardW := inner
				if cols == 2 && len(entries) > 1 {
					cardW = halfW
				}
				rendered := ofBeside(p, cardW, c1)
				for _, r := range rendered {
					lines = append(lines, row(r))
				}
				m.hits = append(m.hits, serverBrowserHit{x: 3, y: cardY, width: cardW, height: len(rendered), index: i})
			}
		}
	}

	for len(lines) < height-footerRows {
		lines = append(lines, "")
	}
	message := ofDimText(p, "仅查看已保存连接；默认标记不代表在线状态。")
	if len(entries) > 0 && width >= 68 {
		entry := entries[m.selected]
		if !entry.local {
			message = ofDimText(p, entry.id+" · "+entry.name)
		}
	}
	if m.message != "" {
		message = ofInk(p, m.message, ofWarn)
	}
	lines = append(lines, row(message))
	if footerRows == 3 {
		lines = append(lines, "")
	}
	lines = append(lines, row(ofFoot(p, []ofKey{
		{"enter", "查看"}, {"↑↓ / Tab", "选择"}, {"/", "筛选"}, {"r", "重读配置"}, {"q / Esc", "退出"},
	}, fmt.Sprintf("%d/%d", minInt(len(entries), m.selected+1), len(entries)), inner)))
	return lines[:minInt(len(lines), height)]
}

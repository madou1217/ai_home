package main

import (
	"fmt"
	"strings"
)

func buildServerBrowserFrame(m *serverBrowserModel, options lsOptions, width, height int) []string {
	p := newPickerPalette()
	inner := maxInt(1, width-5)
	row := func(text string) string { return "  " + ofPad(ofCut(text, inner), inner) }
	m.hits = nil
	if width < 24 || height < 8 {
		return []string{row("请放大终端窗口"), row("q 退出")}
	}
	entries := m.filtered()
	m.selected = maxInt(0, minInt(m.selected, len(entries)-1))
	headerRows, footerRows, stride := 6, 3, 3
	if height < 12 {
		headerRows, footerRows, stride = 3, 2, 2
	}
	m.pageSize = maxInt(1, (height-headerRows-footerRows)/stride)
	start := m.selected / m.pageSize * m.pageSize
	end := minInt(len(entries), start+m.pageSize)
	scope := "全部账号"
	if len(options.Providers) > 0 {
		scope = strings.Join(options.Providers, ", ")
	}
	if options.FilterID > 0 {
		scope += fmt.Sprintf(" · #%d", options.FilterID)
	}
	lines := []string{
		row(ofTopBar(p, inner, "Server", nil)),
		row(ofDimText(p, "选择 → 查看账号 → 返回 · 不更改默认 Server")),
		"",
		row(ofEnds(ofBold(p, "选择 Server"), ofDimText(p, scope), inner)),
	}
	query := ofDimText(p, "↑↓ / Tab 选择 · Enter / 点击查看")
	if m.editing {
		query = ofInk(p, "❯ ", ofPink) + truncateInputTail(m.query, maxInt(1, inner-3)) + ofInk(p, "▏", ofPink)
	} else if m.query != "" {
		query = ofDimText(p, "筛选 ") + ofBold(p, m.query)
	}
	lines = append(lines, row(query), "")
	if height < 12 {
		lines = []string{lines[0], lines[3], row(query)}
	}
	for i := start; i < end; i++ {
		entry := entries[i]
		name, meta := lsCleanLine(entry.name), ""
		if entry.local {
			meta = "LOCAL"
		} else if entry.active {
			meta = "★ 默认"
		}
		selected := i == m.selected
		mark := "  "
		if selected {
			mark = ofInk(p, "› ", ofPink)
			name = ofBold(p, name)
		}
		if meta != "" {
			// Reserve the right-hand marker before clipping long profile names.
			name = ofCut(name, maxInt(1, inner-4-ofSize(meta)))
		}
		first := ofEnds(mark+name, ofDimText(p, meta), inner-2)
		detail := lsCleanLine(entry.endpoint)
		if !entry.local && !entry.keyConfigured {
			detail += " · 未配置管理密钥"
		}
		second := "  " + ofDimText(p, ofCut(detail, inner-4))
		y := len(lines) + 1
		if selected && p.selectedRowBG() != "" {
			bg := p.selectedRowBG()
			lines = append(lines, row(bg+ofPad(first, inner)+"\x1b[0m"), row(bg+ofPad(second, inner)+"\x1b[0m"))
		} else {
			lines = append(lines, row(first), row(second))
		}
		m.hits = append(m.hits, serverBrowserHit{y, i}, serverBrowserHit{y + 1, i})
		if stride == 3 {
			lines = append(lines, "")
		}
	}
	if len(entries) == 0 {
		lines = append(lines, row(ofDimText(p, "没有匹配的 Server · Esc 清空筛选")))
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

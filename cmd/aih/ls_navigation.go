package main

import (
	"fmt"
	"strings"
)

var lsTabs = []struct{ key, label string }{
	{"", "全部"}, {"ok", "可用"}, {"active", "请求中"}, {"throttled", "限流"}, {"error", "需处理"}, {"disabled", "停用"},
}

type lsHit struct {
	x, y, width, tab int
	provider, action string
}

func (m *lsScreenModel) tabSupported(index int) bool {
	return m.data.Source == nil || lsTabs[index].key != "active"
}

func (m *lsScreenModel) changeTab(delta int) {
	for step := 0; step < len(lsTabs); step++ {
		m.tab = (m.tab + delta + len(lsTabs)) % len(lsTabs)
		if m.tabSupported(m.tab) {
			break
		}
	}
	m.offset = 0
	m.help = false
}

func (m *lsScreenModel) filteredGroups() []lsGroup {
	groups := collectLSGroups(m.data, m.query)
	out := make([]lsGroup, 0, len(groups))
	for _, group := range groups {
		if m.provider != "" && m.provider != group.provider {
			continue
		}
		accounts := make([]*lsAccount, 0, len(group.accounts))
		for _, a := range group.accounts {
			bucket := lsStatusBucket(a, lsAccountActivity(a, m.activities))
			wanted := lsTabs[m.tab].key
			if wanted == "" || bucket == wanted || wanted == "ok" && bucket == "active" {
				accounts = append(accounts, a)
			}
		}
		if len(accounts) > 0 {
			out = append(out, lsGroup{provider: group.provider, accounts: accounts})
		}
	}
	return out
}

func (m *lsScreenModel) tabsLine(p pickerPalette, width, x, y int) string {
	parts := make([]string, 0, len(lsTabs))
	total := 0
	for i, tab := range lsTabs {
		if !m.tabSupported(i) {
			continue
		}
		total += ofSize(tab.label) + 4
	}
	if total > width {
		label := "‹ " + lsTabs[m.tab].label + " ›"
		m.hits = append(m.hits, lsHit{x: x, y: y, width: minInt(width, ofSize(label)), action: "next-tab"})
		return ofEnds(ofPill(p, label, ofPink), ofDimText(p, "Tab 切换"), width)
	}
	used := 0
	for i, tab := range lsTabs {
		if !m.tabSupported(i) {
			continue
		}
		label := " " + tab.label + " "
		if i == m.tab {
			label = ofPill(p, tab.label, ofPink)
		} else {
			label = ofDimText(p, label)
		}
		m.hits = append(m.hits, lsHit{x: x + used, y: y, width: ofSize(label), tab: i, action: "tab"})
		used += ofSize(label) + 2
		parts = append(parts, label)
	}
	return strings.Join(parts, "  ")
}

func (m *lsScreenModel) handleMouse(ev terminalMouseEvent, width, height int) {
	if ev.release {
		return
	}
	if ev.wheel != 0 {
		m.offset += ev.wheel * 3
		return
	}
	if ev.button != 0 {
		return
	}
	for _, hit := range m.hits {
		if ev.y != hit.y || ev.x < hit.x || ev.x >= hit.x+hit.width {
			continue
		}
		switch hit.action {
		case "back-servers":
			m.returnRequested = true
		case "tab":
			m.tab = hit.tab
			m.offset = 0
			m.help = false
		case "provider":
			if m.provider == hit.provider {
				m.provider = ""
			} else {
				m.provider = hit.provider
			}
			m.offset = 0
		case "next-tab":
			m.changeTab(1)
		case "prev-page":
			m.offset -= maxInt(1, m.pageSize)
		case "next-page":
			m.offset += maxInt(1, m.pageSize)
		}
		return
	}
}

func lsPageLabel(offset, room, total int) string {
	if total <= room {
		return fmt.Sprintf("%d 行", total)
	}
	// The last page may overlap the previous one to avoid an almost-empty screen.
	pages := (total + room - 1) / room
	page := (offset+room-1)/room + 1
	if page > pages {
		page = pages
	}
	return fmt.Sprintf("‹ %d/%d ›", page, pages)
}

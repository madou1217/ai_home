package main

import (
	"fmt"
	"time"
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
	m.cardPage = 0
	m.freeScroll = false
	m.help = false
	m.detail = false
	m.growStart = time.Now()
}

// stepCardPage 在卡片网格模式下按整页翻页，并把焦点同步移动到目标页首张卡片，
// 确保翻页/滚轮/点击 ‹ › 永远可靠直达最后一页、绝不回弹。
func (m *lsScreenModel) stepCardPage(delta int) {
	if len(m.cardPages) == 0 {
		return
	}
	next := m.cardPage + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.cardPages) {
		next = len(m.cardPages) - 1
	}
	if next == m.cardPage {
		return
	}
	m.cardPage = next
	if len(m.cardPages[next]) > 0 {
		m.selectedKey = m.cardPages[next][0]
	}
	m.freeScroll = false
	m.growStart = time.Now()
}

func (m *lsScreenModel) flatAccounts() []*lsAccount {
	groups := m.filteredGroups()
	out := make([]*lsAccount, 0, 32)
	for _, g := range groups {
		out = append(out, g.accounts...)
	}
	return out
}

func (m *lsScreenModel) ensureSelection(accounts []*lsAccount) int {
	if len(accounts) == 0 {
		m.selectedKey = ""
		return -1
	}
	for i, a := range accounts {
		if lsAccountKey(a) == m.selectedKey {
			return i
		}
	}
	m.selectedKey = lsAccountKey(accounts[0])
	return 0
}

func (m *lsScreenModel) selectedAccount(accounts []*lsAccount) *lsAccount {
	idx := m.ensureSelection(accounts)
	if idx < 0 || idx >= len(accounts) {
		return nil
	}
	return accounts[idx]
}

func (m *lsScreenModel) moveSelection(delta int) {
	accounts := m.flatAccounts()
	if len(accounts) == 0 {
		return
	}
	idx := m.ensureSelection(accounts)
	next := idx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(accounts) {
		next = len(accounts) - 1
	}
	m.selectedKey = lsAccountKey(accounts[next])
	m.freeScroll = false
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
	items := make([]ofTabItem, 0, len(lsTabs))
	origIdx := make([]int, 0, len(lsTabs))
	activePos := 0
	for i, tab := range lsTabs {
		if !m.tabSupported(i) {
			continue
		}
		if i == m.tab {
			activePos = len(items)
		}
		items = append(items, ofTabItem{Label: tab.label})
		origIdx = append(origIdx, i)
	}
	rail, railHits := ofRenderTabRail(p, items, activePos, width, x, y, "lstab")
	for _, rh := range railHits {
		switch rh.action {
		case "lstab:prev":
			m.hits = append(m.hits, lsHit{x: rh.x, y: rh.y, width: rh.width, action: "prev-tab"})
		case "lstab:next":
			m.hits = append(m.hits, lsHit{x: rh.x, y: rh.y, width: rh.width, action: "next-tab"})
		default:
			var pos int
			if _, err := fmt.Sscanf(rh.action, "lstab:%d", &pos); err == nil && pos >= 0 && pos < len(origIdx) {
				m.hits = append(m.hits, lsHit{x: rh.x, y: rh.y, width: rh.width, tab: origIdx[pos], action: "tab"})
			}
		}
	}
	return rail
}

func (m *lsScreenModel) handleMouse(ev terminalMouseEvent, width, height int) string {
	if ev.release {
		return ""
	}
	if ev.wheel != 0 {
		if !m.tableMode && !m.detail && !m.help && (m.finder == nil || !m.finder.open) && len(m.cardPages) > 1 {
			if ev.wheel > 0 {
				m.stepCardPage(1)
			} else {
				m.stepCardPage(-1)
			}
			return ""
		}
		m.freeScroll = true
		maxOff := maxInt(0, m.scrollTotal-m.pageSize)
		m.offset = maxInt(0, minInt(maxOff, m.offset+ev.wheel*3))
		return ""
	}
	if ev.button != 0 {
		return ""
	}
	if hit, ok := ofMatchNavDockHit(m.navHits, ev); ok {
		if hit.IsFinder {
			return "ctrl-k"
		}
		if hit.Req.View != ofViewAccounts || hit.Req.Server != "" || hit.Req.Provider != "" {
			r := hit.Req
			m.jumpTarget = &r
			return "nav-jump"
		}
		return ""
	}
	if m.finder != nil && m.finder.open {
		if idx, ok := m.finder.rowHits[ev.y]; ok {
			m.finder.selected = idx
			return "enter"
		}
		return ""
	}
	for _, hit := range m.hits {
		if ev.y != hit.y || ev.x < hit.x || ev.x >= hit.x+hit.width {
			continue
		}
		switch hit.action {
		case "back-servers":
			m.returnRequested = true
		case "alert-prev":
			alerts := lsCollectAlerts(m, time.Now())
			if len(alerts) > 0 {
				m.alertIdx = (m.alertIdx - 1 + len(alerts)) % len(alerts)
				m.alertPausedAt = time.Now()
			}
		case "alert-next":
			alerts := lsCollectAlerts(m, time.Now())
			if len(alerts) > 0 {
				m.alertIdx = (m.alertIdx + 1) % len(alerts)
				m.alertPausedAt = time.Now()
			}
		case "alert-jump":
			targetKey := hit.provider
			if targetKey == "" {
				targetKey = m.activeAlertKey
			}
			m.jumpToAlert(targetKey)
		case "detail-back":
			m.detail = false
			m.detailConfirmAction = ""
			m.offset = 0
		case "detail-prev":
			m.moveSelection(-1)
			m.detailConfirmAction = ""
			m.offset = 0
		case "detail-next":
			m.moveSelection(1)
			m.detailConfirmAction = ""
			m.offset = 0
		case "detail-refresh-usage", "detail-set-default", "detail-toggle-enabled",
			"detail-open-usage", "detail-open-models", "detail-copy-ref", "detail-copy-cmd":
			return hit.action
		case "open-usage":
			r := ofNavRequest{View: ofViewUsage}
			m.jumpTarget = &r
			return "nav-jump"
		case "tab":
			m.tab = hit.tab
			m.offset = 0
			m.cardPage = 0
			m.freeScroll = false
			m.help = false
			m.detail = false
			m.growStart = time.Now()
		case "provider":
			if m.provider == hit.provider {
				m.provider = ""
			} else {
				m.provider = hit.provider
			}
			m.offset = 0
			m.cardPage = 0
			m.freeScroll = false
			m.detail = false
			m.growStart = time.Now()
		case "mode-cards":
			if m.tableMode {
				m.tableMode = false
				m.offset = 0
				m.cardPage = 0
				m.freeScroll = false
				m.growStart = time.Now()
			}
		case "mode-table":
			if !m.tableMode {
				m.tableMode = true
				m.offset = 0
				m.freeScroll = false
				m.growStart = time.Now()
			}
		case "toggle-view":
			m.tableMode = !m.tableMode
			m.offset = 0
			m.cardPage = 0
			m.freeScroll = false
			m.growStart = time.Now()
		case "prev-tab":
			m.changeTab(-1)
		case "next-tab":
			m.changeTab(1)
		case "prev-page":
			if !m.tableMode && !m.detail && !m.help && len(m.cardPages) > 0 {
				m.stepCardPage(-1)
			} else {
				m.freeScroll = true
				m.offset = maxInt(0, m.offset-maxInt(1, m.pageSize))
			}
		case "next-page":
			if !m.tableMode && !m.detail && !m.help && len(m.cardPages) > 0 {
				m.stepCardPage(1)
			} else {
				m.freeScroll = true
				maxOff := maxInt(0, m.scrollTotal-m.pageSize)
				m.offset = minInt(maxOff, m.offset+maxInt(1, m.pageSize))
			}
		}
		return ""
	}
	if action := terminalHitAction(m.footerHits, ev); action != "" {
		return action
	}
	if !m.detail && !m.help {
		for _, card := range m.cardHits {
			if ev.y >= card.y && ev.y < card.y+card.height && ev.x >= card.x && ev.x < card.x+card.width {
				now := time.Now()
				m.freeScroll = false
				if card.key == m.lastClickKey && now.Sub(m.lastClickAt) >= 50*time.Millisecond && now.Sub(m.lastClickAt) <= 450*time.Millisecond {
					m.selectedKey = card.key
					m.detail = true
					m.offset = 0
				} else {
					m.selectedKey = card.key
				}
				m.lastClickKey = card.key
				m.lastClickAt = now
				return ""
			}
		}
	}
	return ""
}

func lsPageLabel(offset, room, total int) string {
	if total <= room {
		return fmt.Sprintf("%d 行", total)
	}
	pages := (total + room - 1) / room
	if offset >= total-room {
		return fmt.Sprintf("‹ %d/%d ›", pages, pages)
	}
	page := offset/room + 1
	if offset > 0 && offset%room != 0 && page < pages {
		page++
	}
	if page > pages {
		page = pages
	}
	return fmt.Sprintf("‹ %d/%d ›", page, pages)
}

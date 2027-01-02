package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

type appDeskCardHit struct {
	x, y, width, height int
	id                  string
}

func (state *appDeskState) visibleInstances() []appsessions.Instance {
	if len(state.instances) == 0 {
		return nil
	}
	needle := strings.ToLower(strings.TrimSpace(state.query))
	out := make([]appsessions.Instance, 0, len(state.instances))
	for _, inst := range state.instances {
		switch state.filterTab {
		case 1:
			if !inst.Proxied {
				continue
			}
		case 2:
			if inst.Proxied {
				continue
			}
		}
		if needle != "" {
			node, proto, _, _, laneDesc := resolveInstanceProxyInfo(inst, state.pool, state.proxy, state.tcpRTT)
			acct := state.accountLabels[strings.TrimSpace(inst.AccountRef)]
			hay := strings.ToLower(strings.Join([]string{
				inst.Name, inst.AppID, inst.Kind, inst.Status,
				inst.ProxyURL, inst.ProxyRegion, inst.EgressLabel,
				node, proto, laneDesc, acct,
				fmt.Sprint(inst.PIDs),
			}, " "))
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		out = append(out, inst)
	}
	return out
}

func (state *appDeskState) proxiedCount() int {
	n := 0
	for _, inst := range state.instances {
		if inst.Proxied {
			n++
		}
	}
	return n
}

func (state *appDeskState) stepCardPage(delta int) {
	if len(state.cardPages) == 0 {
		return
	}
	next := state.cardPage + delta
	if next < 0 {
		next = 0
	}
	if next >= len(state.cardPages) {
		next = len(state.cardPages) - 1
	}
	if next == state.cardPage {
		return
	}
	state.cardPage = next
	if len(state.cardPages[next]) > 0 {
		state.selectedID = state.cardPages[next][0]
		state.clampSelection()
	}
	state.growStart = time.Now()
}

func (state *appDeskState) detailRowCount() int {
	if state.inspect == nil {
		return 0
	}
	switch state.detailTab {
	case 1:
		return len(state.inspect.LiveFlows) + len(state.inspect.Sockets)
	case 2:
		return len(state.inspect.Traces)
	default:
		return 0
	}
}

func (state *appDeskState) moveDetailRow(delta int) {
	n := state.detailRowCount()
	if n <= 0 {
		state.detailSelected, state.detailScroll = 0, 0
		return
	}
	next := state.detailSelected + delta
	if next < 0 {
		next = 0
	}
	if next >= n {
		next = n - 1
	}
	state.detailSelected = next
}

func (state *appDeskState) handleMouse(ev terminalMouseEvent) string {
	if ev.release {
		return ""
	}
	if ev.wheel != 0 {
		if state.finder != nil && state.finder.open {
			return ""
		}
		if state.detail {
			state.moveDetailRow(ev.wheel * 2)
			return ""
		}
		if !state.tableMode && !state.detail && !state.help && len(state.cardPages) > 1 {
			if ev.wheel > 0 {
				state.stepCardPage(1)
			} else {
				state.stepCardPage(-1)
			}
			return ""
		}
		state.move(ev.wheel * 2)
		return ""
	}
	if ev.button != 0 {
		return ""
	}
	if hit, ok := ofMatchNavDockHit(state.navHits, ev); ok {
		if hit.IsFinder {
			state.help, state.editing = false, false
			state.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
			return ""
		}
		if hit.Req.View != ofViewApps {
			r := hit.Req
			state.jumpReq = &r
		}
		return ""
	}
	if state.finder != nil && state.finder.open {
		if idx, ok := state.finder.rowHits[ev.y]; ok {
			state.finder.selected = idx
			if chosen, closed := state.finder.handleKey("enter"); closed && chosen != nil && chosen.Req.View != ofViewApps {
				r := chosen.Req
				state.jumpReq = &r
			}
		}
		return ""
	}
	if action := terminalHitAction(state.actionHits, ev); action != "" {
		switch {
		case action == "open-proxy-pool":
			r := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
			state.jumpReq = &r
			return ""
		case action == "mode-cards":
			if state.tableMode {
				state.tableMode = false
				state.cardPage, state.offset = 0, 0
				state.growStart = time.Now()
			}
			return ""
		case action == "mode-table":
			if !state.tableMode {
				state.tableMode = true
				state.offset = 0
				state.growStart = time.Now()
			}
			return ""
		case action == "dtab:prev":
			state.detailTab = (state.detailTab + 2) % 3
			state.detailSelected, state.detailScroll = 0, 0
			return ""
		case action == "dtab:next":
			state.detailTab = (state.detailTab + 1) % 3
			state.detailSelected, state.detailScroll = 0, 0
			return ""
		case action == "dtab:0":
			state.detailTab, state.detailSelected, state.detailScroll = 0, 0, 0
			return ""
		case action == "dtab:1":
			state.detailTab, state.detailSelected, state.detailScroll = 1, 0, 0
			return ""
		case action == "dtab:2":
			state.detailTab, state.detailSelected, state.detailScroll = 2, 0, 0
			return ""
		case action == "refresh-inspect":
			return "f"
		case action == "tab:prev":
			state.filterTab = (state.filterTab + 2) % 3
			state.cardPage, state.offset, state.detail, state.help, state.growStart = 0, 0, false, false, time.Now()
			state.clampSelection()
			return ""
		case action == "tab:next":
			state.filterTab = (state.filterTab + 1) % 3
			state.cardPage, state.offset, state.detail, state.help, state.growStart = 0, 0, false, false, time.Now()
			state.clampSelection()
			return ""
		case action == "tab:0" || action == "tab-0":
			state.filterTab, state.cardPage, state.offset, state.detail, state.help, state.growStart = 0, 0, 0, false, false, time.Now()
			state.clampSelection()
			return ""
		case action == "tab:1" || action == "tab-1":
			state.filterTab, state.cardPage, state.offset, state.detail, state.help, state.growStart = 1, 0, 0, false, false, time.Now()
			state.clampSelection()
			return ""
		case action == "tab:2" || action == "tab-2":
			state.filterTab, state.cardPage, state.offset, state.detail, state.help, state.growStart = 2, 0, 0, false, false, time.Now()
			state.clampSelection()
			return ""
		case action == "prev-page":
			if !state.tableMode && !state.detail && len(state.cardPages) > 0 {
				state.stepCardPage(-1)
			} else {
				state.move(-maxInt(1, state.pageSize))
			}
			return ""
		case action == "next-page":
			if !state.tableMode && !state.detail && len(state.cardPages) > 0 {
				state.stepCardPage(1)
			} else {
				state.move(maxInt(1, state.pageSize))
			}
			return ""
		default:
			return action
		}
	}
	if !state.detail && !state.help {
		for _, ch := range state.cardHits {
			if ev.y >= ch.y && ev.y < ch.y+ch.height && ev.x >= ch.x && ev.x < ch.x+ch.width {
				now := time.Now()
				if ch.id == state.lastClickID && now.Sub(state.lastClickAt) >= 50*time.Millisecond && now.Sub(state.lastClickAt) <= 450*time.Millisecond {
					state.selectedID = ch.id
					state.clampSelection()
					state.detail = true
				} else {
					state.selectedID = ch.id
					state.clampSelection()
				}
				state.lastClickID = ch.id
				state.lastClickAt = now
				return ""
			}
		}
		if id, ok := state.rowHits[ev.y]; ok {
			now := time.Now()
			if id == state.lastClickID && now.Sub(state.lastClickAt) >= 50*time.Millisecond && now.Sub(state.lastClickAt) <= 450*time.Millisecond {
				state.selectedID = id
				state.clampSelection()
				state.detail = true
			} else {
				state.selectedID = id
				state.clampSelection()
			}
			state.lastClickID = id
			state.lastClickAt = now
		}
	}
	return ""
}

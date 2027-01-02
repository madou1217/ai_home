package main

import "strings"

type ssHit struct {
	x, y, width, index, project int
	detail                      bool
}

func (state *pickerState) handleMouse(ev terminalMouseEvent) {
	state.clearConfirm()
	if ev.release {
		return
	}
	if ev.wheel != 0 {
		if state.help || state.detail {
			state.scrollOffset += ev.wheel * 3
			state.manualScroll = true
		} else {
			state.move(ev.wheel * 3)
		}
		return
	}
	if ev.button != 0 {
		return
	}
	if hit, ok := ofMatchNavDockHit(state.navHits, ev); ok {
		if hit.IsFinder {
			state.help = false
			state.filtering = false
			state.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
			return
		}
		if hit.Req.View != ofViewSessions {
			r := hit.Req
			state.jumpReq = &r
		}
		return
	}
	if state.finder != nil && state.finder.open {
		if idx, ok := state.finder.rowHits[ev.y]; ok {
			state.finder.selected = idx
			if chosen, closed := state.finder.handleKey("enter"); closed && chosen != nil {
				if chosen.Req.View != ofViewSessions {
					r := chosen.Req
					state.jumpReq = &r
				}
			}
		}
		return
	}
	for _, hit := range state.hits {
		if ev.y != hit.y || ev.x < hit.x || ev.x >= hit.x+hit.width {
			continue
		}
		if hit.project > 0 {
			state.jumpToProject(hit.project)
			return
		}
		if hit.detail {
			state.detail = !state.detail
			return
		}
		state.selected = hit.index
		state.syncActiveProject()
		return
	}
}

func (state *pickerState) cycleProject(delta int) {
	rows := state.visibleRows()
	paths := []string{}
	seen := map[string]bool{}
	for _, row := range rows {
		path := sessionProjectPath(row)
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return
	}
	at := 0
	for i, path := range paths {
		if path == state.activeProject {
			at = i
			break
		}
	}
	target := paths[(at+delta+len(paths))%len(paths)]
	for i, row := range rows {
		if strings.TrimSpace(sessionProjectPath(row)) == strings.TrimSpace(target) {
			state.selected = i
			state.syncActiveProject()
			return
		}
	}
}

func (state *pickerState) scrollOverlay(key string) bool {
	switch key {
	case "up", "k":
		state.scrollOffset--
	case "down", "j":
		state.scrollOffset++
	case "pgup", "left":
		state.scrollOffset -= maxInt(1, state.pageSize*2)
	case "pgdown", "right":
		state.scrollOffset += maxInt(1, state.pageSize*2)
	case "home":
		state.scrollOffset = 0
	case "end":
		state.scrollOffset = int(^uint(0) >> 1)
	default:
		return false
	}
	state.clearConfirm()
	state.manualScroll = true
	return true
}

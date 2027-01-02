package main

func appDeskTabs(p pickerPalette, state *appDeskState, width int) string {
	left, right := ofDimText(p, " 实例 "), ofDimText(p, " 详情 ")
	if state.detail {
		right = ofPill(p, "详情", ofPink)
	} else {
		left = ofPill(p, "实例", ofPink)
	}
	hint := "Tab 切换 · 点击选择 · 滚轮滚动"
	if width < 70 {
		hint = "Tab 切换"
	}
	return ofEnds(left+"  "+right, ofDimText(p, hint), width)
}

func (state *appDeskState) handleMouse(ev terminalMouseEvent) {
	if ev.release {
		return
	}
	if ev.wheel != 0 {
		state.move(ev.wheel * 3)
		return
	}
	if ev.button != 0 {
		return
	}
	if ev.y == 5 {
		if ev.x >= 3 && ev.x < 9 {
			state.detail = false
		}
		if ev.x >= 9 && ev.x < 17 {
			state.detail = true
		}
		return
	}
	if ev.y >= state.rowStart && ev.y < state.rowStart+state.pageSize {
		next := state.offset + ev.y - state.rowStart
		if next >= 0 && next < len(state.instances) {
			state.selected = next
		}
	}
}

package main

// Apply only fetched facts; selection, marks, confirmations and viewport belong
// to the UI loop. A slow proxy status request must never hold up keyboard input.
func (state *appDeskState) applyRefresh(next *appDeskState) {
	selectedID := ""
	if current := state.current(); current != nil {
		selectedID = current.ID
	}
	state.loading = false
	state.instances, state.historyCount = next.instances, next.historyCount
	state.proxy, state.proxyErr = next.proxy, next.proxyErr
	state.initialized, state.lastActive, state.reconnects = next.initialized, next.lastActive, next.reconnects
	if next.toast != "" {
		state.toast, state.toastTone, state.toastUntil = next.toast, next.toastTone, next.toastUntil
	}
	for i, instance := range state.instances {
		if instance.ID == selectedID {
			state.selected = i
			break
		}
	}
	state.clampSelection()
}

package main

import (
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// reconcileTitleState lets an explicit transcript turn boundary clear a stale
// hook "working" snapshot. This happens when a provider exits a turn without
// delivering Stop/StopFailure (for example Codex turns that end with an HTTP
// failure): the title would otherwise spin forever after reattach.
func reconcileTitleState(state sessionevents.SessionState, activity sessionread.Activity, now time.Time) sessionevents.SessionState {
	next, message := sessionread.TerminalTurnState(state.TurnState, state.TurnBoundaryAt(), activity)
	if next == state.TurnState {
		next = sessionread.ReconcileStaleWorking(state.TurnState, state.LastEventAt, activity, now)
		if next == state.TurnState {
			return state
		}
		message = "turn ended without terminal hook"
	}
	state.TurnState = next
	if message != "" {
		state.Error = &sessionevents.StateError{Message: message}
	}
	return state
}

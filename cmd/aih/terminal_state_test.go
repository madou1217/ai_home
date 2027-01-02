package main

import (
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

func TestReconcileTitleStateClearsStaleWorkingAfterFailedCodexTurn(t *testing.T) {
	state := sessionevents.SessionState{TurnState: "working", LastEventAt: 1000}
	activity := sessionread.Activity{
		TerminalState: "failed",
		TerminalAt:    time.UnixMilli(2000),
		TerminalError: "unexpected status 503 Service Unavailable",
	}
	got := reconcileTitleState(state, activity, time.Now())
	if got.TurnState != "failed" || got.Error == nil || got.Error.Message != activity.TerminalError {
		t.Fatalf("reconciled state = %+v, want failed with transcript error", got)
	}
	ctx := terminaltitle.Context{TurnState: got.TurnState, ErrorMessage: got.Error.Message}
	if terminaltitle.Working(ctx) {
		t.Fatal("failed reconciled turn must not render as working")
	}
}

func TestReconcileTitleStateClearsStaleWorkingAfterSuccessfulCodexTurn(t *testing.T) {
	state := sessionevents.SessionState{TurnState: "working", LastEventAt: 1000}
	activity := sessionread.Activity{TerminalState: "completed", TerminalAt: time.UnixMilli(2000)}
	got := reconcileTitleState(state, activity, time.Now())
	if got.TurnState != "completed" {
		t.Fatalf("reconciled turn state = %q, want completed", got.TurnState)
	}
	if terminaltitle.Working(terminaltitle.Context{TurnState: got.TurnState}) {
		t.Fatal("completed reconciled turn must not render as working")
	}
}

func TestReconcileTitleStateIgnoresLateHookTicksAfterTurnStart(t *testing.T) {
	state := sessionevents.SessionState{
		TurnState:     "working",
		TurnStartedAt: 1000,
		LastEventAt:   5000,
		LastEvent:     &sessionevents.LastEventInfo{Type: "turn-updated", At: 5000},
	}
	activity := sessionread.Activity{
		TerminalState: "failed",
		TerminalAt:    time.UnixMilli(2000),
		TerminalError: "unexpected status 503 Service Unavailable",
	}
	got := reconcileTitleState(state, activity, time.Now())
	if got.TurnState != "failed" || got.Error == nil || got.Error.Message != activity.TerminalError {
		t.Fatalf("reconciled state = %+v, want failed with transcript error", got)
	}
}

func TestReconcileTitleStateKeepsNewTurnStartedAfterOldTerminal(t *testing.T) {
	state := sessionevents.SessionState{
		TurnState:     "working",
		TurnStartedAt: 3000,
		LastEventAt:   5000,
	}
	activity := sessionread.Activity{TerminalState: "completed", TerminalAt: time.UnixMilli(2000)}
	got := reconcileTitleState(state, activity, time.Now())
	if got.TurnState != "working" {
		t.Fatalf("reconciled turn state = %q, want working for a newer turn start", got.TurnState)
	}
}

func TestReconcileTitleStateHandlesLegacyLateTickSnapshot(t *testing.T) {
	state := sessionevents.SessionState{
		TurnState:   "working",
		LastEventAt: 5000,
		LastEvent:   &sessionevents.LastEventInfo{Type: "turn-updated", At: 5000},
	}
	activity := sessionread.Activity{
		TerminalState: "failed",
		TerminalAt:    time.UnixMilli(2000),
		TerminalError: "unexpected status 503 Service Unavailable",
	}
	got := reconcileTitleState(state, activity, time.Now())
	if got.TurnState != "failed" {
		t.Fatalf("reconciled turn state = %q, want failed for legacy snapshot", got.TurnState)
	}
}

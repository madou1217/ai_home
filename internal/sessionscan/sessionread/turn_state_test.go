package sessionread

import (
	"testing"
	"time"
)

func TestScanCodexActivityReportsTerminalTurnState(t *testing.T) {
	const at = "2026-12-31T11:26:01.380Z"
	started := `{"type":"event_msg","timestamp":"2026-12-31T11:25:59.000Z","payload":{"type":"task_started"}}`
	cases := []struct {
		name      string
		terminal  string
		wantState string
		wantError string
	}{
		{
			name:      "successful task_complete",
			terminal:  `{"type":"event_msg","timestamp":"2026-12-31T11:26:01.380Z","payload":{"type":"task_complete"}}`,
			wantState: "completed",
		},
		{
			name:      "failed task_complete",
			terminal:  `{"type":"event_msg","timestamp":"2026-12-31T11:26:01.380Z","payload":{"type":"task_complete","error":{"message":"unexpected status 503 Service Unavailable"}}}`,
			wantState: "failed",
			wantError: "unexpected status 503 Service Unavailable",
		},
		{
			name:      "turn_aborted",
			terminal:  `{"type":"event_msg","timestamp":"2026-12-31T11:26:01.380Z","payload":{"type":"turn_aborted"}}`,
			wantState: "interrupted",
			wantError: "interrupted",
		},
	}
	wantAt, _ := time.Parse(time.RFC3339Nano, at)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, decided := scanCodexActivity(activityTestLines(started, tc.terminal))
			if !decided || got.Active {
				t.Fatalf("decided=%v active=%v, want decided terminal state", decided, got.Active)
			}
			if got.TerminalState != tc.wantState || got.TerminalError != tc.wantError {
				t.Fatalf("terminal state = %q error = %q, want %q / %q", got.TerminalState, got.TerminalError, tc.wantState, tc.wantError)
			}
			if !got.TerminalAt.Equal(wantAt) {
				t.Fatalf("TerminalAt = %v, want %v", got.TerminalAt, wantAt)
			}
		})
	}
}

func TestScanCodexActivityKeepsActiveTurnWithoutTerminalMarker(t *testing.T) {
	got, decided := scanCodexActivity(activityTestLines(
		`{"type":"event_msg","timestamp":"2026-12-31T11:25:59.000Z","payload":{"type":"task_started"}}`,
	))
	if !decided || !got.Active || got.TerminalState != "" {
		t.Fatalf("activity = %+v decided=%v, want active turn without terminal marker", got, decided)
	}
}

func TestTerminalTurnStateReconcilesOnlyStaleWorking(t *testing.T) {
	activity := Activity{
		TerminalState: "failed",
		TerminalAt:    time.UnixMilli(2000),
		TerminalError: "503 unavailable",
	}
	if got, msg := TerminalTurnState("working", 1000, activity); got != "failed" || msg != "503 unavailable" {
		t.Fatalf("working/stale = %q %q, want failed/503 unavailable", got, msg)
	}
	if got, msg := TerminalTurnState("working", 3000, activity); got != "working" || msg != "" {
		t.Fatalf("working/newer hook = %q %q, want working unchanged", got, msg)
	}
	if got, msg := TerminalTurnState("completed", 1000, activity); got != "completed" || msg != "" {
		t.Fatalf("completed = %q %q, want unchanged", got, msg)
	}
	if got, msg := TerminalTurnState("working", 1000, Activity{TerminalState: "completed", TerminalAt: time.UnixMilli(2000)}); got != "completed" || msg != "" {
		t.Fatalf("working/completed = %q %q, want completed", got, msg)
	}
	if got, msg := TerminalTurnState("working", 1000, Activity{TerminalState: "interrupted", TerminalAt: time.UnixMilli(2000)}); got != "interrupted" || msg != "interrupted" {
		t.Fatalf("working/interrupted = %q %q, want interrupted", got, msg)
	}
}

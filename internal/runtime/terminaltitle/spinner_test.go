package terminaltitle

import (
	"testing"
	"time"
)

func TestWorkingStateMatrix(t *testing.T) {
	cases := []struct {
		name string
		ctx  Context
		want bool
	}{
		{"working turn", Context{TurnState: "working"}, true},
		{"working with question is waiting", Context{TurnState: "working", Question: "继续？"}, false},
		{"live activity without hook state", Context{Activity: "Bash · ls"}, true},
		{"completed quiet", Context{TurnState: "completed"}, false},
		{"completed with live activity", Context{TurnState: "completed", Activity: "Bash · ls"}, true},
		{"completed with running subagents", Context{TurnState: "completed", SubagentsRunning: 1}, true},
		{"subagents without hook state", Context{SubagentsRunning: 2}, true},
		{"waiting", Context{TurnState: "waiting"}, false},
		{"failed", Context{TurnState: "failed", Activity: "Bash · ls"}, false},
		{"interrupted", Context{TurnState: "interrupted", Activity: "Bash · ls"}, false},
		{"closed", Context{TurnState: "closed", Activity: "Bash · ls"}, false},
		{"idle", Context{TurnState: "idle"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Working(tc.ctx); got != tc.want {
				t.Fatalf("Working(%+v) = %v, want %v", tc.ctx, got, tc.want)
			}
		})
	}
}

func TestWorkingSpinnerAnimatesWithoutAdvancingCarousel(t *testing.T) {
	ctx := Context{
		SessionLabel:  "proj",
		ProviderLabel: "codebuddy",
		AccountID:     "5",
		TurnState:     "working",
	}
	frames := Build(ctx)
	if len(frames) != 2 {
		t.Fatalf("frames = %+v, want session + provider frames", frames)
	}
	rotator := NewRotator()
	rotator.SetWorking(true)
	now := time.Unix(1700000000, 0)
	if got, want := rotator.Peek(frames, now), SpinnerFrame(0)+" proj"; got != want {
		t.Fatalf("initial title = %q, want %q", got, want)
	}
	for i := 1; i <= len(spinnerFrames)+1; i++ {
		got := rotator.Spin(frames, now.Add(time.Duration(i)*SpinnerInterval))
		want := SpinnerFrame(i) + " proj"
		if got != want {
			t.Fatalf("spin %d title = %q, want %q", i, got, want)
		}
	}
	// The rotation tick advances the carousel but keeps the current spinner glyph.
	spinner := SpinnerFrame(len(spinnerFrames) + 1)
	if got, want := rotator.Next(frames, now), spinner+" proj"; got != want {
		t.Fatalf("rotation title = %q, want %q", got, want)
	}
	rotator.SetWorking(false)
	if got, want := rotator.Peek(frames, now), "codebuddy:5"; got != want {
		t.Fatalf("idle title = %q, want %q without spinner", got, want)
	}
}

func TestSpinnerPrefixesPinnedActivityAndYieldsToNoticeAndComplete(t *testing.T) {
	ctx := Context{
		SessionLabel:    "proj",
		TurnState:       "working",
		Activity:        "Bash · ls",
		ActivityElapsed: "2s",
	}
	frames := Build(ctx)
	rotator := NewRotator()
	rotator.SetWorking(true)
	now := time.Unix(1700000000, 0)
	if got, want := rotator.Peek(frames, now), SpinnerFrame(0)+" ▶ Bash · ls (2s)"; got != want {
		t.Fatalf("activity title = %q, want %q", got, want)
	}
	// Transient notices replace the frame without a spinner prefix.
	plainFrames := Build(Context{SessionLabel: "proj", TurnState: "working"})
	rotator.Notify("⚠ 已中断", time.Second, now)
	if got, want := rotator.Peek(plainFrames, now), "⚠ 已中断"; got != want {
		t.Fatalf("notice title = %q, want %q without spinner", got, want)
	}
	rotator.ClearNotice()

	completed := Context{SessionLabel: "proj", TurnState: "completed"}
	rotator.SetWorking(Working(completed))
	if got, want := rotator.Peek(Build(completed), now), "✓ proj"; got != want {
		t.Fatalf("completed title = %q, want %q", got, want)
	}
}

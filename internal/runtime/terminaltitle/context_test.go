package terminaltitle

import (
	"testing"
	"time"
)

func TestBuildPinsCompletedCheckmarkWhileQuiet(t *testing.T) {
	frames := Build(Context{SessionLabel: "proj", TurnState: "completed"})
	selected := Select(frames)
	if len(selected) != 1 || selected[0] != "✓ 完成" {
		t.Fatalf("selected = %v, want pinned ✓ 完成", selected)
	}
	if len(frames) < 2 || !frames[1].Attention {
		t.Fatalf("frames = %+v, want completion frame marked attention", frames)
	}

	rotator := NewRotator()
	now := time.Now()
	for i := 0; i < 3; i++ {
		if title := rotator.Next(frames, now.Add(time.Duration(i)*DefaultRotateInterval)); title != "✓ 完成" {
			t.Fatalf("tick %d title = %q, want persistent ✓ 完成", i, title)
		}
	}
}

func TestBuildCompletedCheckmarkYieldsToNextTrigger(t *testing.T) {
	cases := []struct {
		name     string
		ctx      Context
		wantText string
	}{
		{
			name:     "new activity replaces completed",
			ctx:      Context{SessionLabel: "proj", TurnState: "completed", Activity: "Bash · go test", ActivityElapsed: "1s"},
			wantText: "▶ Bash · go test (1s)",
		},
		{
			name:     "question replaces completed",
			ctx:      Context{SessionLabel: "proj", TurnState: "completed", Question: "继续？"},
			wantText: "? 继续？",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frames := Build(tc.ctx)
			selected := Select(frames)
			if len(selected) != 1 || selected[0] != tc.wantText {
				t.Fatalf("selected = %v, want %q", selected, tc.wantText)
			}
			for _, frame := range frames {
				if frame.Text == "✓ 完成" {
					t.Fatalf("frames = %+v, must not include ✓ 完成 while another trigger is active", frames)
				}
			}
		})
	}
}

func TestBuildCompletedCheckmarkSuppressedBySubagentAndRetry(t *testing.T) {
	cases := []struct {
		name string
		ctx  Context
	}{
		{"subagents running", Context{SessionLabel: "proj", TurnState: "completed", SubagentsRunning: 2}},
		{"retry active", Context{SessionLabel: "proj", TurnState: "completed", RetryAttempt: 1}},
		{"working state", Context{SessionLabel: "proj", TurnState: "working"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, frame := range Build(tc.ctx) {
				if frame.Text == "✓ 完成" {
					t.Fatalf("unexpected ✓ 完成 frame for %+v", tc.ctx)
				}
			}
		})
	}
}

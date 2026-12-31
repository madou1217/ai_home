package terminaltitle

import (
	"strings"
	"testing"
	"time"
)

func TestBuildCompletedPrefixesRotatingFramesWithCheckmark(t *testing.T) {
	frames := Build(Context{
		SessionLabel:  "proj",
		ProviderLabel: "codebuddy",
		AccountID:     "5",
		TurnState:     "completed",
	})
	if len(frames) != 2 {
		t.Fatalf("frames = %+v, want session + provider frames", frames)
	}
	for _, frame := range frames {
		if !strings.HasPrefix(frame.Text, "✓ ") {
			t.Fatalf("frame %+v must start with ✓ prefix", frame)
		}
		if frame.Attention {
			t.Fatalf("frame %+v must keep rotating as a normal frame", frame)
		}
	}
	if frames[0].Text != "✓ proj" || frames[1].Text != "✓ codebuddy:5" {
		t.Fatalf("frames = %+v, want prefixed regular frames", frames)
	}
	selected := Select(frames)
	if len(selected) != 2 {
		t.Fatalf("selected = %v, want all rotating frames", selected)
	}

	// The carousel keeps advancing through the normal frames while the ✓ stays.
	rotator := NewRotator()
	now := time.Now()
	want := []string{"✓ proj", "✓ codebuddy:5", "✓ proj"}
	for i, expected := range want {
		if title := rotator.Next(frames, now.Add(time.Duration(i)*DefaultRotateInterval)); title != expected {
			t.Fatalf("tick %d title = %q, want %q", i, title, expected)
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
				if strings.HasPrefix(frame.Text, "✓ ") {
					t.Fatalf("frames = %+v, must not keep ✓ prefix while another trigger is active", frames)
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
				if strings.HasPrefix(frame.Text, "✓ ") {
					t.Fatalf("unexpected ✓ prefix frame for %+v", tc.ctx)
				}
			}
		})
	}
}

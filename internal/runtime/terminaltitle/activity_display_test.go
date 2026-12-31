package terminaltitle

import (
	"strings"
	"testing"
	"time"
)

func TestThinkingActivityAnimatesWithDistinctPhaseGlyph(t *testing.T) {
	cases := []struct {
		name     string
		activity string
		elapsed  string
		wantText string
	}{
		{"generic thinking", "思考中", "0s", "思考中 (0s)"},
		{"waiting model", "等待模型响应", "3s", "等待模型响应 (3s)"},
		{"reasoning summary", "Checking the parser", "1s", "Checking the parser (1s)"},
	}
	phases := []string{"◐", "◓", "◑", "◒"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := Context{
				SessionLabel:    "proj",
				TurnState:       "working",
				Activity:        tc.activity,
				ActivityElapsed: tc.elapsed,
			}
			frames := Build(ctx)
			selected := Select(frames)
			if len(selected) != 1 || selected[0] != tc.wantText {
				t.Fatalf("selected = %v, want %q", selected, tc.wantText)
			}
			if strings.Contains(selected[0], "▶") {
				t.Fatalf("thinking frame still has ▶: %q", selected[0])
			}
			rotator := NewRotator()
			rotator.SetWorking(true)
			now := time.Unix(1700000000, 0)
			for i := 0; i < len(phases)*2; i++ {
				want := phases[i%len(phases)] + " " + tc.wantText
				var got string
				if i == 0 {
					got = rotator.Peek(frames, now)
				} else {
					got = rotator.Spin(frames, now.Add(time.Duration(i)*SpinnerInterval))
				}
				if got != want {
					t.Fatalf("thinking frame %d = %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestToolActivityUsesSemanticIconInsteadOfArrow(t *testing.T) {
	cases := []struct {
		name     string
		activity string
		want     string
	}{
		{"bash", "Bash · ls -la", ">_ ls -la"},
		{"repl shell", "REPL · 运行 sleep 12", ">_ 运行 sleep 12"},
		{"codex exec", "run_command · List files", ">_ List files"},
		{"read", "Read · /tmp/a.go", "▤ /tmp/a.go"},
		{"edit", "Edit · internal/a.go", "✎ internal/a.go"},
		{"grep", "Grep · TODO", "⌕ TODO"},
		{"web", "WebFetch · https://example.com", "↗ https://example.com"},
		{"task", "Task · review", "↳ review"},
		{"plan", "TodoWrite · plan", "☰ plan"},
		{"unknown tool", "mcp__foo__bar · ping", "◇ mcp__foo__bar · ping"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := Context{
				SessionLabel:    "proj",
				TurnState:       "working",
				Activity:        tc.activity,
				ActivityElapsed: "2s",
			}
			frames := Build(ctx)
			want := tc.want + " (2s)"
			selected := Select(frames)
			if len(selected) != 1 || selected[0] != want {
				t.Fatalf("selected = %v, want %q", selected, want)
			}
			rotator := NewRotator()
			rotator.SetWorking(true)
			now := time.Unix(1700000000, 0)
			if got := rotator.Peek(frames, now); got != want {
				t.Fatalf("tool title = %q, want %q", got, want)
			}
			if got := rotator.Spin(frames, now.Add(SpinnerInterval)); got != want {
				t.Fatalf("tool title after tick = %q, want %q without dot spinner", got, want)
			}
		})
	}
}

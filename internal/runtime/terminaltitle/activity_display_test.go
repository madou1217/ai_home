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

func TestShellToolActivityAnimatesPromptCursor(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		activity string
		wantText string
	}{
		{"bash explicit tool kind", "tool", "Bash · ls -la", "ls -la (2s)"},
		{"bash inferred tool kind", "", "Bash · ls -la", "ls -la (2s)"},
		{"repl shell", "tool", "REPL · 运行 sleep 12", "运行 sleep 12 (2s)"},
		{"codex exec", "tool", "run_command · List files", "List files (2s)"},
		{"powershell", "tool", "powershell · Get-ChildItem", "Get-ChildItem (2s)"},
		{"shell name only", "tool", "Bash", "Bash (2s)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := Context{
				SessionLabel:    "proj",
				TurnState:       "working",
				Activity:        tc.activity,
				ActivityKind:    tc.kind,
				ActivityElapsed: "2s",
			}
			frames := Build(ctx)
			selected := Select(frames)
			if len(selected) != 1 || selected[0] != tc.wantText {
				t.Fatalf("selected = %v, want %q", selected, tc.wantText)
			}
			if strings.Contains(selected[0], ">_") {
				t.Fatalf("shell frame still has static >_ icon: %q", selected[0])
			}
			phases := []string{"❯█", "❯▓", "❯▒", "❯░"}
			rotator := NewRotator()
			rotator.SetWorking(true)
			now := time.Unix(1700000000, 0)
			for i := 0; i < 2*len(phases); i++ {
				want := phases[i%len(phases)] + " " + tc.wantText
				var got string
				if i == 0 {
					got = rotator.Peek(frames, now)
				} else {
					got = rotator.Spin(frames, now.Add(time.Duration(i)*SpinnerInterval))
				}
				if got != want {
					t.Fatalf("shell frame %d = %q, want %q", i, got, want)
				}
			}
		})
	}
	if got, want := ActivityStatic("tool", "Bash · 检查文件 (11s)"), "❯█ 检查文件 (11s)"; got != want {
		t.Fatalf("static shell activity = %q, want %q", got, want)
	}
	if strings.Contains(ActivityStatic("tool", "Bash · ls"), ">_") {
		t.Fatalf("static shell activity still has >_: %q", ActivityStatic("tool", "Bash · ls"))
	}
}

func TestToolActivityUsesSemanticIconInsteadOfArrow(t *testing.T) {
	cases := []struct {
		name     string
		activity string
		want     string
	}{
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

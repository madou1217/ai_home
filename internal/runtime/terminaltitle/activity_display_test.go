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

func TestModelLifecycleActivitiesUseDistinctAnimations(t *testing.T) {
	thinking := map[string]bool{"◐": true, "◓": true, "◑": true, "◒": true}
	cases := []struct {
		name     string
		kind     string
		activity string
		phases   []string
		static   string
	}{
		{"thinking text", "", "思考中", []string{"◐", "◓", "◑", "◒"}, "◐ 思考中"},
		{"thinking kind", "thinking", "思考中", []string{"◐", "◓", "◑", "◒"}, "◐ 思考中"},
		{"waiting model text", "", "等待模型响应", []string{"·", "•", "●", "•"}, "· 等待模型响应"},
		{"waiting model kind", "waiting", "等待模型响应", []string{"·", "•", "●", "•"}, "· 等待模型响应"},
		{"model streaming text", "", "模型输出中", []string{"▁", "▄", "▇", "▄"}, "▁ 模型输出中"},
		{"model streaming kind", "streaming", "模型输出中", []string{"▁", "▄", "▇", "▄"}, "▁ 模型输出中"},
		{"compacting context text", "", "压缩上下文中", []string{"◰", "◳", "◲", "◱"}, "◰ 压缩上下文中"},
		{"compacting context kind", "compacting", "压缩上下文中", []string{"◰", "◳", "◲", "◱"}, "◰ 压缩上下文中"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := Context{
				SessionLabel:    "proj",
				TurnState:       "working",
				Activity:        tc.activity,
				ActivityKind:    tc.kind,
				ActivityElapsed: "3s",
			}
			frames := Build(ctx)
			wantText := tc.activity + " (3s)"
			selected := Select(frames)
			if len(selected) != 1 || selected[0] != wantText {
				t.Fatalf("selected = %v, want %q", selected, wantText)
			}
			rotator := NewRotator()
			rotator.SetWorking(true)
			now := time.Unix(1700000000, 0)
			for i := 0; i < len(tc.phases)*2; i++ {
				want := tc.phases[i%len(tc.phases)] + " " + wantText
				var got string
				if i == 0 {
					got = rotator.Peek(frames, now)
				} else {
					got = rotator.Spin(frames, now.Add(time.Duration(i)*SpinnerInterval))
				}
				if got != want {
					t.Fatalf("frame %d = %q, want %q", i, got, want)
				}
				if tc.activity != "思考中" && thinking[strings.Fields(got)[0]] {
					t.Fatalf("non-thinking state %q reused thinking glyph: %q", tc.activity, got)
				}
			}
			if got := ActivityStatic(tc.kind, tc.activity); got != tc.static {
				t.Fatalf("static activity = %q, want %q", got, tc.static)
			}
		})
	}
}

func TestQuestionActivityUsesIconAndExtractedPrompt(t *testing.T) {
	const question = "数据迁移方案定了：现有生产数据很少且可完整迁移（沙箱已验证）。切流时采用哪种方式？ (+1)"
	cases := []struct {
		name     string
		activity string
		want     string
	}{
		{"claude ask user question", "AskUserQuestion · " + question, "? " + question},
		{"codex request user input", "request_user_input · 网络阻塞怎么办？", "? 网络阻塞怎么办？"},
		{"question name only", "AskUserQuestion", "? AskUserQuestion"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := Context{
				SessionLabel:    "proj",
				TurnState:       "working",
				Activity:        tc.activity,
				ActivityKind:    "tool",
				ActivityElapsed: "3m12s",
			}
			frames := Build(ctx)
			want := tc.want + " (3m12s)"
			selected := Select(frames)
			if len(selected) != 1 || selected[0] != want {
				t.Fatalf("selected = %v, want %q", selected, want)
			}
			if strings.Contains(selected[0], "{") || strings.Contains(selected[0], "questions") {
				t.Fatalf("question title leaked raw json or tool name: %q", selected[0])
			}
			if strings.Contains(selected[0], "▶") {
				t.Fatalf("question title still has legacy arrow: %q", selected[0])
			}
			rotator := NewRotator()
			rotator.SetWorking(true)
			if got := rotator.Peek(frames, time.Unix(1700000000, 0)); got != want {
				t.Fatalf("question title = %q, want %q", got, want)
			}
			if got := ActivityStatic("tool", tc.activity); got != tc.want {
				t.Fatalf("static question activity = %q, want %q", got, tc.want)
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

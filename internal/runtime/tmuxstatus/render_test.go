package tmuxstatus

import (
	"strings"
	"testing"
)

func TestRenderDefaultLeftShowsActivityBetweenSIDAndTitle(t *testing.T) {
	cfg := Config{Theme: ThemePlain}
	base := Data{
		Provider:     "codebuddy",
		CLIID:        "6",
		NativeID:     "a635a70f-1111-2222",
		SessionTitle: "Simple greeting",
	}

	without := renderDefaultLeft(cfg, base)
	if want := "codebuddy##6 │ sid 11112222 │ Simple greeting"; without != want {
		t.Fatalf("without activity = %q, want %q", without, want)
	}

	base.Activity = "Bash · 检查文件"
	with := renderDefaultLeft(cfg, base)
	if want := "codebuddy##6 │ sid 11112222 │ ❯█ 检查文件 │ Simple greeting"; with != want {
		t.Fatalf("with activity = %q, want %q", with, want)
	}
	if strings.Contains(with, "▶") {
		t.Fatalf("statusline still has ▶: %q", with)
	}

	// The default template path must surface the same activity segment.
	left, _ := Render(cfg, base, "", "", false)
	if left != with {
		t.Fatalf("Render left = %q, want %q", left, with)
	}

	base.Activity = "思考中"
	thinking := renderDefaultLeft(cfg, base)
	if want := "codebuddy##6 │ sid 11112222 │ ◐ 思考中 │ Simple greeting"; thinking != want {
		t.Fatalf("thinking statusline = %q, want %q", thinking, want)
	}
	base.ActivityKind = "waiting"
	base.Activity = "等待模型响应"
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ · 等待模型响应 │ Simple greeting"; got != want {
		t.Fatalf("waiting statusline = %q, want %q", got, want)
	}
	base.ActivityKind = "streaming"
	base.Activity = "模型输出中"
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ ▁ 模型输出中 │ Simple greeting"; got != want {
		t.Fatalf("streaming statusline = %q, want %q", got, want)
	}
	base.ActivityKind = "compacting"
	base.Activity = "压缩上下文中"
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ ◰ 压缩上下文中 │ Simple greeting"; got != want {
		t.Fatalf("compacting statusline = %q, want %q", got, want)
	}
}

func TestRenderDefaultLeftTruncatesLongActivity(t *testing.T) {
	cfg := Config{Theme: ThemePlain}
	d := Data{
		Provider:     "agy",
		CLIID:        "1",
		NativeID:     "55555555-aaaa-bbbb",
		SessionTitle: "hi",
		Activity:     "Foo · " + strings.Repeat("a", 60),
	}
	got := renderDefaultLeft(cfg, d)
	wantActivity := "◇ Foo · " + strings.Repeat("a", 42) + "…"
	if !strings.Contains(got, wantActivity) {
		t.Fatalf("long activity not truncated to 50 cells: %q", got)
	}
	if strings.Contains(got, strings.Repeat("a", 43)) {
		t.Fatalf("activity should be capped at 50 cells: %q", got)
	}
}

func TestRenderDefaultLeftSyncsTitleAnimationAndStates(t *testing.T) {
	cfg := Config{Theme: ThemePlain}
	base := Data{
		Provider:     "codebuddy",
		CLIID:        "6",
		NativeID:     "a635a70f-1111-2222",
		SessionTitle: "Simple greeting",
	}

	// 思考中四相位与 title 使用同一帧族并随 Frame 推进。
	base.Activity = "思考中"
	base.ActivityKind = "thinking"
	for frame, glyph := range []string{"◐", "◓", "◑", "◒"} {
		base.Frame = frame
		want := "codebuddy##6 │ sid 11112222 │ " + glyph + " 思考中 │ Simple greeting"
		if got := renderDefaultLeft(cfg, base); got != want {
			t.Fatalf("thinking frame %d = %q, want %q", frame, got, want)
		}
		if !base.Animating() {
			t.Fatalf("thinking frame %d should animate", frame)
		}
	}

	// Shell 提示符光标同样推进帧。
	base.Activity = "Bash · 检查文件"
	base.ActivityKind = "tool"
	base.Frame = 1
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ ❯▓ 检查文件 │ Simple greeting"; got != want {
		t.Fatalf("shell frame = %q, want %q", got, want)
	}

	// Tool 图标静态不翻转相位。
	base.Activity = "Read · /tmp/a.go"
	base.ActivityKind = "tool"
	base.Frame = 0
	first := renderDefaultLeft(cfg, base)
	base.Frame = 3
	if got := renderDefaultLeft(cfg, base); got != first {
		t.Fatalf("tool frame changed with animation index: %q vs %q", got, first)
	}
	if base.Animating() {
		t.Fatalf("tool activity should not request animation ticks")
	}

	// 完成后 title 段常驻 ✓。
	completed := base
	completed.Activity = ""
	completed.ActivityKind = ""
	completed.TurnState = "completed"
	completed.Frame = 0
	if got, want := renderDefaultLeft(cfg, completed), "codebuddy##6 │ sid 11112222 │ ✓ Simple greeting"; got != want {
		t.Fatalf("completed statusline = %q, want %q", got, want)
	}

	// 子任务运行时显示共享标签，且不显示完成 ✓。
	subagents := completed
	subagents.SubagentsRunning = 1
	if got, want := renderDefaultLeft(cfg, subagents), "codebuddy##6 │ sid 11112222 │ ↳ 子任务运行中 ×1 │ ⠋ Simple greeting"; got != want {
		t.Fatalf("subagent statusline = %q, want %q", got, want)
	}

	// 工作中无具体活动时用默认转圈前缀，与 title 帧一致。
	working := base
	working.Activity = ""
	working.ActivityKind = ""
	working.TurnState = "working"
	working.Frame = 1
	if got, want := renderDefaultLeft(cfg, working), "codebuddy##6 │ sid 11112222 │ ⠙ Simple greeting"; got != want {
		t.Fatalf("working idle statusline = %q, want %q", got, want)
	}

	// 提问等注意态优先，抑制旧的活动文本。
	asked := base
	asked.Activity = "思考中"
	asked.ActivityKind = "thinking"
	asked.Question = "要不要继续？"
	asked.TurnState = "working"
	if got, want := renderDefaultLeft(cfg, asked), "[? 要不要继续？] │ codebuddy##6 │ sid 11112222 │ Simple greeting"; got != want {
		t.Fatalf("question statusline = %q, want %q", got, want)
	}

	// 自定义模板的 {activity} 与默认左栏使用同一动画帧。
	tmpl := Config{Theme: ThemePlain, Type: TypeTemplate, Left: "{activity}|{title}"}
	tmplData := Data{SessionTitle: "S", Activity: "思考中", ActivityKind: "thinking", Frame: 1}
	if left, _ := Render(tmpl, tmplData, "", "", false); left != "◓ 思考中|S" {
		t.Fatalf("template activity = %q, want %q", left, "◓ 思考中|S")
	}
}

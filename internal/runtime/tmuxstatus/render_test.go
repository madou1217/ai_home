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

	base.Activity = "Bash · 检查文件 (11s)"
	with := renderDefaultLeft(cfg, base)
	if want := "codebuddy##6 │ sid 11112222 │ ❯█ 检查文件 (11s) │ Simple greeting"; with != want {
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

	base.Activity = "思考中 (5s)"
	thinking := renderDefaultLeft(cfg, base)
	if want := "codebuddy##6 │ sid 11112222 │ ◐ 思考中 (5s) │ Simple greeting"; thinking != want {
		t.Fatalf("thinking statusline = %q, want %q", thinking, want)
	}
	base.ActivityKind = "waiting"
	base.Activity = "等待模型响应 (3s)"
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ · 等待模型响应 (3s) │ Simple greeting"; got != want {
		t.Fatalf("waiting statusline = %q, want %q", got, want)
	}
	base.ActivityKind = "streaming"
	base.Activity = "模型输出中 (3s)"
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ ▁ 模型输出中 (3s) │ Simple greeting"; got != want {
		t.Fatalf("streaming statusline = %q, want %q", got, want)
	}
	base.ActivityKind = "compacting"
	base.Activity = "压缩上下文中 (3s)"
	if got, want := renderDefaultLeft(cfg, base), "codebuddy##6 │ sid 11112222 │ ◰ 压缩上下文中 (3s) │ Simple greeting"; got != want {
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

func TestRenderDefaultLeftKeepsActivityElapsedWhenTruncating(t *testing.T) {
	cfg := Config{Theme: ThemePlain}
	long := "Cross-referencing account identifiers and temporal markers reveals a critical conflict (2m05s)"
	got := renderDefaultLeft(cfg, Data{
		Provider:     "agy",
		CLIID:        "2",
		NativeID:     "55555555-aaaa-bbbb",
		SessionTitle: "hi",
		Activity:     long,
	})
	if !strings.Contains(got, "… (2m05s) │ hi") {
		t.Fatalf("elapsed suffix should survive activity truncation: %q", got)
	}
	short := renderDefaultLeft(cfg, Data{
		Provider:     "codebuddy",
		CLIID:        "6",
		NativeID:     "55555555-aaaa-bbbb",
		SessionTitle: "hi",
		Activity:     "Bash · 检查文件 (11s)",
	})
	if !strings.Contains(short, "❯█ 检查文件 (11s) │ hi") {
		t.Fatalf("short activity with elapsed changed: %q", short)
	}
}

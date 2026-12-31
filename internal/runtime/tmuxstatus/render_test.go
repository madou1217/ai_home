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
	if want := "codebuddy##6 │ sid 11112222 │ ▶ Bash · 检查文件 (11s) │ Simple greeting"; with != want {
		t.Fatalf("with activity = %q, want %q", with, want)
	}

	// The default template path must surface the same activity segment.
	left, _ := Render(cfg, base, "", "", false)
	if left != with {
		t.Fatalf("Render left = %q, want %q", left, with)
	}
}

func TestRenderDefaultLeftTruncatesLongActivity(t *testing.T) {
	cfg := Config{Theme: ThemePlain}
	d := Data{
		Provider:     "agy",
		CLIID:        "1",
		NativeID:     "55555555-aaaa-bbbb",
		SessionTitle: "hi",
		Activity:     strings.Repeat("a", 60),
	}
	got := renderDefaultLeft(cfg, d)
	wantActivity := "▶ " + strings.Repeat("a", 48) + "…"
	if !strings.Contains(got, wantActivity) {
		t.Fatalf("long activity not truncated to 48 cells: %q", got)
	}
	if strings.Contains(got, strings.Repeat("a", 49)) {
		t.Fatalf("activity should be capped at 48 cells: %q", got)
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
	if !strings.Contains(short, "▶ Bash · 检查文件 (11s) │ hi") {
		t.Fatalf("short activity with elapsed changed: %q", short)
	}
}

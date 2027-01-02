package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCommandActivityPolicySkipsSessionPickerAndAttach(t *testing.T) {
	for _, args := range [][]string{
		{"ss"},
		{"ss", "p-session"},
		{"sessions"},
		{"sessions", "--list"},
	} {
		label, startupOnly := commandActivityPolicy(args)
		if label != "" || startupOnly {
			t.Fatalf("commandActivityPolicy(%q) = (%q, %v), want no lifecycle activity", args, label, startupOnly)
		}
	}
	label, startupOnly := commandActivityPolicy([]string{"doctor"})
	if label != "aih doctor" || startupOnly {
		t.Fatalf("commandActivityPolicy(doctor) = (%q, %v), want finite action activity", label, startupOnly)
	}
}

func TestCommandActivityLiveStatusStaysOnOneLine(t *testing.T) {
	var output bytes.Buffer
	now := time.Now()
	activity := &commandActivity{
		output: &output, label: "aih doctor", phase: "aih doctor · 执行中",
		started: now, changed: now, width: 80, palette: newPickerPalette(),
		stop: make(chan struct{}), stopped: make(chan struct{}),
	}
	close(activity.stopped)
	activity.liveStatus("…", "aih doctor · 正在准备", ofDim)
	first := output.String()
	if strings.Contains(first, "\n") {
		t.Fatalf("initial live status appended a newline: %q", first)
	}
	activity.liveStatus("…", "aih doctor · 执行中 · 已用时 2s · Ctrl+C 中断", ofDim)
	rendered := output.String()
	if strings.Contains(rendered, "\n") {
		t.Fatalf("heartbeat appended scrollback lines: %q", rendered)
	}
	if strings.Count(rendered, "\r\x1b[2K") != 1 {
		t.Fatalf("heartbeat did not overwrite the live line in place: %q", rendered)
	}
	activity.result("aih doctor · 执行结束", false)
	after := output.String()[len(rendered):]
	if !strings.HasPrefix(after, "\r\x1b[2K") || strings.Count(after, "\n") != 1 {
		t.Fatalf("result did not replace the live line and terminate it: %q", after)
	}

	var handedOff bytes.Buffer
	other := &commandActivity{
		output: &handedOff, label: "aih doctor", phase: "aih doctor · 执行中",
		started: now, changed: now, width: 80, palette: newPickerPalette(),
		stop: make(chan struct{}), stopped: make(chan struct{}),
	}
	close(other.stopped)
	other.liveStatus("…", "aih doctor · 正在准备", ofDim)
	other.handoff()
	if got := handedOff.String(); !strings.HasSuffix(got, "\r\x1b[2K") {
		t.Fatalf("handoff left the transient status behind: %q", got)
	}
}

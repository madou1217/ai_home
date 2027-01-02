package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/term"
)

// terminalScreen owns the alternate screen, modes and frame cache. It never
// wraps stdio or reads stdin; the input pump is stopped before Close/attach.
// Mouse tracking is button-only (not motion), so ordinary selection remains
// available with the terminal's Shift modifier. AIH_MOUSE=0 opts out entirely.
type terminalScreen struct {
	output        io.Writer
	width, height int
	lines         []string
	mouse         bool
	closed        sync.Once
}

func terminalInteractive(input io.Reader, output io.Writer) bool {
	file, ok := input.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) || !terminalWriterIsTTY(output) || os.Getenv("AIH_TUI") == "0" {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	if name == "dumb" {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	for _, prefix := range []string{"xterm", "tmux", "screen", "rxvt", "kitty", "alacritty", "wezterm", "foot", "iterm", "vte", "konsole"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	// Unknown/legacy terminals get a stable snapshot, not unsupported cursor,
	// alternate-screen or mouse sequences. Capability claims may opt in.
	return os.Getenv("COLORTERM") == "truecolor" && name != "vt100" && name != "vt220"
}

func openTerminalScreen(output io.Writer) *terminalScreen {
	handoffTerminalActivity()
	s := &terminalScreen{output: output, mouse: os.Getenv("AIH_MOUSE") != "0"}
	modes := "\x1b[?1049h\x1b[0m\x1b[?25l\x1b[?2004h"
	if s.mouse {
		modes += "\x1b[?1000h\x1b[?1006h"
	}
	_, _ = io.WriteString(output, modes)
	return s
}

func (s *terminalScreen) Close() {
	s.closed.Do(func() {
		_, _ = io.WriteString(s.output, "\x1b[?2026l\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[2J\x1b[H\x1b[?25h\x1b[?1049l\r\x1b[K")
	})
}

func (s *terminalScreen) Draw(lines []string, width, height int) error {
	width, height = maxInt(1, width), maxInt(1, height)
	var body strings.Builder
	if s.lines == nil || width != s.width || height != s.height {
		s.lines = nil
		body.WriteString("\x1b[2J\x1b[H")
	}
	next := make([]string, minInt(len(lines), height))
	for i := range next {
		// Keep the last physical column unused. This avoids delayed autowrap
		// and the bottom-right scroll even on terminals ignoring synchronized IO.
		next[i] = ofCut(terminalCellText(lines[i]), maxInt(0, width-1))
		if i < len(s.lines) && s.lines[i] == next[i] {
			continue
		}
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m%s\x1b[0m\x1b[K", i+1, next[i])
	}
	if len(next) < len(s.lines) {
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[J", len(next)+1)
	}
	if body.Len() == 0 {
		return nil
	}
	if _, err := io.WriteString(s.output, "\x1b[?2026h"+body.String()+"\x1b[?2026l"); err != nil {
		return err
	}
	s.width, s.height, s.lines = width, height, next
	return nil
}

func terminalMotionEnabled() bool {
	return os.Getenv("AIH_MOTION") != "0" && os.Getenv("AIH_REDUCED_MOTION") != "1" && os.Getenv("TERM") != "dumb"
}

package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/term"
)

var (
	ofAltScreenDepth   atomic.Int32
	ofPendingAltHeld   atomic.Bool
	ofAltScreenOutMu   sync.Mutex
	ofAltScreenOut     io.Writer
)

// ofHoldPendingAltScreen 在旧视图关闭前预先加锁 Alt-Screen（供 runOFNavLoop 接管），
// 防止首次从独立视图切入跨视图循环时退回主屏造成闪烁。
func ofHoldPendingAltScreen(output io.Writer) {
	if output == nil || !terminalWriterIsTTY(output) {
		return
	}
	if ofPendingAltHeld.CompareAndSwap(false, true) {
		ofAltScreenOutMu.Lock()
		ofAltScreenOut = output
		ofAltScreenOutMu.Unlock()
		if ofAltScreenDepth.Add(1) == 1 {
			modes := "\x1b[?1049h\x1b[0m\x1b[?25l\x1b[?2004h"
			if os.Getenv("AIH_MOUSE") != "0" {
				modes += "\x1b[?1000h\x1b[?1006h"
			}
			_, _ = io.WriteString(output, modes)
		}
	}
}

// ofAdoptOrHoldAltScreen 在 runOFNavLoop 入口接管外层 Alt-Screen 租约，
// 返回的 release() 在用户最终退出 aih 时才执行完整干净退屏。
func ofAdoptOrHoldAltScreen(output io.Writer) func() {
	if output == nil || !terminalWriterIsTTY(output) {
		return func() {}
	}
	if !ofPendingAltHeld.CompareAndSwap(true, false) {
		ofAltScreenOutMu.Lock()
		ofAltScreenOut = output
		ofAltScreenOutMu.Unlock()
		if ofAltScreenDepth.Add(1) == 1 {
			modes := "\x1b[?1049h\x1b[0m\x1b[?25l\x1b[?2004h"
			if os.Getenv("AIH_MOUSE") != "0" {
				modes += "\x1b[?1000h\x1b[?1006h"
			}
			_, _ = io.WriteString(output, modes)
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			ofStopActiveTransitionImmediate()
			if ofAltScreenDepth.Add(-1) <= 0 {
				ofAltScreenDepth.Store(0)
				ofPendingAltHeld.Store(false)
				ofAltScreenOutMu.Lock()
				w := ofAltScreenOut
				ofAltScreenOut = nil
				ofAltScreenOutMu.Unlock()
				if w == nil {
					w = output
				}
				_, _ = io.WriteString(w, "\x1b[?2026l\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[2J\x1b[H\x1b[?25h\x1b[?1049l\r\x1b[K")
			}
		})
	}
}

// terminalScreen owns the alternate screen, modes and frame cache. It never
// wraps stdio or reads stdin; the input pump is stopped before Close/attach.
// Mouse tracking is button-only (not motion), so ordinary selection remains
// available with the terminal's Shift modifier. AIH_MOUSE=0 opts out entirely.
type terminalScreen struct {
	output        io.Writer
	width, height int
	lines         []string
	mouse         bool
	borrowedAlt   bool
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
	borrowed := ofAltScreenDepth.Load() > 0
	s := &terminalScreen{output: output, mouse: os.Getenv("AIH_MOUSE") != "0", borrowedAlt: borrowed}
	var modes string
	if borrowed {
		// 已在跨视图持有的 Alt-Screen 内：绝不再发 ?1049h 与清屏，杜绝一切闪烁。
		modes = "\x1b[0m\x1b[?25l\x1b[?2004h"
	} else {
		modes = "\x1b[?1049h\x1b[0m\x1b[?25l\x1b[?2004h"
	}
	if s.mouse {
		modes += "\x1b[?1000h\x1b[?1006h"
	}
	_, _ = io.WriteString(output, modes)
	return s
}

func (s *terminalScreen) Close() {
	s.closed.Do(func() {
		if s.borrowedAlt || ofAltScreenDepth.Load() > 0 {
			// 外层跨视图导航仍持有 Alt-Screen：保持画面稳定，直接由流光过渡页原子覆盖。
			_, _ = io.WriteString(s.output, "\x1b[?2026l\x1b[0m\x1b[?25l")
			return
		}
		_, _ = io.WriteString(s.output, "\x1b[?2026l\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[2J\x1b[H\x1b[?25h\x1b[?1049l\r\x1b[K")
	})
}

func (s *terminalScreen) Draw(lines []string, width, height int) error {
	// 若当前正运行 AI HOME 流光过渡加载页，在首次正式绘制前从容收束并原子接管屏幕。
	ofCompleteActiveTransition()

	width, height = maxInt(1, width), maxInt(1, height)
	var body strings.Builder
	fullRepaint := s.lines == nil || width != s.width || height != s.height
	if fullRepaint {
		s.lines = nil
		if !s.borrowedAlt {
			body.WriteString("\x1b[2J\x1b[H")
		} else {
			// 复用的 Alt-Screen 绝不先发 \x1b[2J 白屏清空：直接逐行原子覆写 + 尾行清零，零屏闪。
			body.WriteString("\x1b[H")
		}
	}
	next := make([]string, minInt(len(lines), height))
	for i := range next {
		// Keep the last physical column unused. This avoids delayed autowrap
		// and the bottom-right scroll even on terminals ignoring synchronized IO.
		next[i] = ofCut(terminalCellText(lines[i]), maxInt(0, width-1))
		if !fullRepaint && i < len(s.lines) && s.lines[i] == next[i] {
			continue
		}
		fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m%s\x1b[0m\x1b[K", i+1, next[i])
	}
	if fullRepaint && len(next) < height {
		for r := len(next) + 1; r <= height; r++ {
			fmt.Fprintf(&body, "\x1b[%d;1H\x1b[0m\x1b[K", r)
		}
	} else if len(next) < len(s.lines) {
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

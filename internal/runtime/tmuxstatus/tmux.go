package tmuxstatus

import (
	"strconv"
	"strings"
	"unicode"
)

// SessionOptionArgs returns tmux CLI arguments (starting with ";") that apply
// non-content, session-local statusline options — never -g, so other sessions
// and the user's global tmux.conf stay untouched. Left/right content is set by
// ContentOptionArgs (pushed by the pane's resident aih process, not #() jobs,
// because tmux does not re-run #() on its status-interval timer while a TUI is idle).
func SessionOptionArgs(cfg Config, session, windowLabel string) []string {
	// Trailing ':' makes tmux's cmd_find_target resolve session part exactly.
	targetSession := "=" + session + ":"
	targetWindow := "=" + session + ":"
	args := make([]string, 0, 80)
	add := func(argv ...string) {
		args = append(args, ";")
		args = append(args, argv...)
	}
	setSession := func(key, value string) {
		add("set-option", "-t", targetSession, key, value)
	}
	setWindow := func(key, value string) {
		add("set-option", "-w", "-t", targetWindow, key, value)
	}

	if !cfg.Enabled {
		setSession("status", "off")
		return args
	}

	setSession("status", "on")
	setSession("status-style", StatusStyle(cfg))
	setSession("status-left-length", "300")
	setSession("status-right-length", "200")
	setSession("status-interval", strconv.Itoa(cfg.Interval))

	// Each managed session has exactly one window; hiding the window list locally
	// removes the noisy 0:aih-go* segment next to our custom left bar.
	setWindow("window-status-separator", "")
	setWindow("window-status-format", "")
	setWindow("window-status-current-format", "")
	setWindow("automatic-rename", "off")
	setWindow("allow-rename", "off")
	if label := cleanWindowLabel(windowLabel); label != "" {
		add("rename-window", "-t", targetWindow, label)
	}
	return args
}

// ContentOptionArgs builds session-local status-left/status-right updates for
// the requested sides. Values must already be tmux-formatted (Render output).
func ContentOptionArgs(session, left, right string, setLeft, setRight bool) []string {
	target := "=" + session + ":"
	args := make([]string, 0, 8)
	if setLeft {
		args = append(args, ";", "set-option", "-t", target, "status-left", left)
	}
	if setRight {
		args = append(args, ";", "set-option", "-t", target, "status-right", right)
	}
	return args
}

func cleanWindowLabel(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	runes := []rune(value)
	if len(runes) > 40 {
		runes = runes[:40]
	}
	return string(runes)
}

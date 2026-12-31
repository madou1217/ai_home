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
// Plain-text copies are stored alongside in @aih_status_left / @aih_status_right
// so statusline selection can copy exactly what is displayed.
func ContentOptionArgs(session, left, right string, setLeft, setRight bool) []string {
	target := "=" + session + ":"
	args := make([]string, 0, 24)
	if setLeft {
		args = append(args, ";", "set-option", "-t", target, "status-left", left)
		args = append(args, ";", "set-option", "-t", target, "@aih_status_left_raw", left)
		args = append(args, ";", "set-option", "-t", target, "@aih_status_left", PlainText(left))
	}
	if setRight {
		args = append(args, ";", "set-option", "-t", target, "status-right", right)
		args = append(args, ";", "set-option", "-t", target, "@aih_status_right_raw", right)
		args = append(args, ";", "set-option", "-t", target, "@aih_status_right", PlainText(right))
	}
	return args
}

// CopyBindingArgs returns key bindings on the dedicated aih tmux socket that
// make the managed statusline mouse-selectable: dragging across a status range
// copies the selected columns, double-click copies the whole side. Bindings
// live on the aih-owned socket server, never the user's default tmux server.
func CopyBindingArgs(socket, exe, tmuxPath string) []string {
	socket = strings.TrimSpace(socket)
	exe = strings.TrimSpace(exe)
	tmuxPath = strings.TrimSpace(tmuxPath)
	if socket == "" || exe == "" {
		return nil
	}
	if tmuxPath == "" {
		tmuxPath = "tmux"
	}
	args := make([]string, 0, 96)
	bind := func(key string, background bool, command string) {
		if background {
			args = append(args, ";", "bind-key", "-T", "root", key, "run-shell", "-b", command)
			return
		}
		args = append(args, ";", "bind-key", "-T", "root", key, "run-shell", command)
	}
	sockArg := shellQuote(socket)
	exeArg := shellQuote(exe)
	selectCommand := func(action, side string) string {
		return exeArg + " __tmux-status-select " + action + " " + sockArg +
			" '#{session_id}' " + side + " '#{client_width}' '#{mouse_x}' '#{client_name}'"
	}
	clearCommand := exeArg + " __tmux-status-select clear " + sockArg + " '#{session_id}'"
	dragCommand := exeArg + " __tmux-status-copy " + sockArg +
		" '#{session_id}' '#{client_name}' '#{client_width}' '#{mouse_x}'"
	wholeCommand := func(side string) string {
		return exeArg + " __tmux-status-copy " + sockArg +
			" '#{session_id}' '#{client_name}' '#{client_width}' 0 '" + side + "'"
	}
	// Press and drag on either status side highlights the selected columns live;
	// releasing copies them. Double-click copies the whole side: tmux reports it
	// through DoubleClick1Status* for fast clicks, while the helper detects
	// slower clicks itself from the second MouseDown.
	bind("MouseDown1StatusLeft", false, selectCommand("select", "left"))
	bind("MouseDown1StatusRight", false, selectCommand("select", "right"))
	bind("MouseDrag1StatusLeft", false, selectCommand("highlight", "left"))
	bind("MouseDrag1StatusRight", false, selectCommand("highlight", "right"))
	bind("MouseUp1StatusLeft", false, clearCommand)
	bind("MouseUp1StatusRight", false, clearCommand)
	bind("MouseDragEnd1StatusLeft", true, dragCommand)
	bind("MouseDragEnd1StatusRight", true, dragCommand)
	bind("MouseDragEnd1Status", true, dragCommand)
	bind("MouseDragEnd1StatusDefault", true, dragCommand)
	bind("DoubleClick1StatusLeft", true, wholeCommand("left"))
	bind("DoubleClick1StatusRight", true, wholeCommand("right"))
	return args
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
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

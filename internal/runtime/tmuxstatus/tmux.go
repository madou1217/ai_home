package tmuxstatus

import (
	"strconv"
	"strings"
	"unicode"
)

// ShellJoin quotes argv for POSIX sh.
func ShellJoin(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "'\\''") + "'"
	}
	return strings.Join(quoted, " ")
}

// JobCommand builds a tmux #(...) job for the internal status command.
// Inside tmux format strings, % and # expand before the shell sees the command,
// so literal % / # in paths are doubled first (verified against real tmux).
func JobCommand(exe, subcommand, side, home, socket, session string) string {
	inner := ShellJoin([]string{exe, subcommand, side, home, socket, session})
	escaped := strings.ReplaceAll(inner, "%", "%%")
	escaped = strings.ReplaceAll(escaped, "#", "##")
	return "#(" + escaped + ")"
}

// SessionOptionArgs returns tmux CLI arguments (starting with ";") that apply
// session-local statusline options only — never -g, so other sessions and the
// user's global tmux.conf stay untouched.
func SessionOptionArgs(cfg Config, exe, subcommand, home, socket, session, windowLabel string) []string {
	// Trailing ':' makes tmux's cmd_find_target resolve this as session name
	// exactly ("=name" without colon is treated as a window name by set-option).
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
	setSession("status-left", JobCommand(exe, subcommand, "left", home, socket, session))
	setSession("status-right", JobCommand(exe, subcommand, "right", home, socket, session))
	setSession("status-left-length", "300")
	setSession("status-right-length", "200")
	setSession("status-interval", strconv.Itoa(cfg.Interval))

	// Each managed session has exactly one window; the tmux window list (0:aih-go*)
	// adds noise next to our custom left bar, so hide it locally for this session.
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

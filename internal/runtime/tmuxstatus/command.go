package tmuxstatus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const maxCommandOutputBytes = 64 << 10

type boundedBuffer struct {
	buf []byte
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remaining := maxCommandOutputBytes - len(b.buf)
	if remaining > 0 {
		if len(p) > remaining {
			b.buf = append(b.buf, p[:remaining]...)
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string { return string(b.buf) }

// CommandPayload builds the JSON document fed on stdin to custom statusLine
// commands. Mirrors Claude Code's statusLine schema so existing provider scripts
// (model.display_name, workspace.current_dir, session_id, cwd/current_dir) work
// unchanged, with aih-specific fields under "aih".
func CommandPayload(d Data) map[string]any {
	elapsedSeconds := int64(0)
	if !d.CreatedAt.IsZero() {
		elapsedSeconds = int64(d.now().Sub(d.CreatedAt).Seconds())
		if elapsedSeconds < 0 {
			elapsedSeconds = 0
		}
	}
	modelName := strings.TrimSpace(d.Model)
	return map[string]any{
		"session_id":   d.NativeID,
		"cwd":          d.CWD,
		"current_dir":  d.CWD,
		"workspace":    map[string]any{"current_dir": d.CWD, "project_dir": d.CWD},
		"model":        map[string]any{"id": modelName, "display_name": modelName},
		"session_name": d.DisplayTitle(),
		"aih": map[string]any{
			"provider":            d.Provider,
			"harness":             d.Harness,
			"account_provider":    d.AccountProvider,
			"cli_id":              d.EffectiveCLIID(),
			"account_id":          d.EffectiveCLIID(),
			"account_ref":         d.AccountRef,
			"native_session_id":   d.NativeID,
			"session_id_short":    d.ShortSessionID(),
			"session_title":       d.DisplayTitle(),
			"project":             d.Project,
			"turn_state":          d.TurnState,
			"activity":            d.ActivityDisplay(),
			"activity_kind":       d.ActivityKind,
			"subagents_running":   d.SubagentsRunning,
			"context_pct":         d.ContextPct,
			"tokens":              d.Tokens,
			"usage_label":         d.UsageLabel,
			"usage_remaining_pct": d.UsageRemain,
			"gateway":             d.Gateway,
			"tmux_socket":         d.TmuxSocket,
			"tmux_session":        d.TmuxSession,
			"duration":            d.durationText(),
			"elapsed_seconds":     elapsedSeconds,
		},
	}
}

// RunCommand executes a user statusLine command and returns tmux-ready left and
// right strings. Accepts 1 line (left only), 2 lines (left\nright), or a JSON
// object {"left":"...","right":"..."}.
func RunCommand(ctx context.Context, command string, d Data) (string, string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", "", errors.New("empty statusline command")
	}
	payload, err := json.Marshal(CommandPayload(d))
	if err != nil {
		return "", "", err
	}
	cmd := commandForStatusline(ctx, command)
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &boundedBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = nil // discarded: script stderr never leaks into the tmux bar
	cmd.Env = statuslineCommandEnv()
	if err := cmd.Run(); err != nil {
		return "", "", err
	}
	raw := strings.TrimSpace(stdout.String())
	if raw == "" {
		return "", "", errors.New("statusline command produced empty output")
	}
	if strings.HasPrefix(raw, "{") {
		var obj struct {
			Left  *string `json:"left"`
			Right *string `json:"right"`
		}
		if json.Unmarshal([]byte(raw), &obj) == nil && (obj.Left != nil || obj.Right != nil) {
			left, right := "", ""
			if obj.Left != nil {
				left = ToTmux(*obj.Left)
			}
			if obj.Right != nil {
				right = ToTmux(*obj.Right)
			}
			return left, right, nil
		}
	}
	lines := make([]string, 0, 2)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "", "", errors.New("statusline command produced empty lines")
	}
	if len(lines) == 1 {
		return ToTmux(lines[0]), "", nil
	}
	return ToTmux(lines[0]), ToTmux(lines[1]), nil
}

func statuslineCommandEnv() []string {
	env := os.Environ()
	home := os.Getenv("HOME")
	extraPaths := []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
	if home != "" {
		extraPaths = append([]string{filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin")}, extraPaths...)
	}
	pathValue := os.Getenv("PATH")
	for _, dir := range extraPaths {
		if !pathContains(pathValue, dir) {
			pathValue = strings.TrimRight(pathValue, ":") + ":" + dir
		}
	}
	env = setEnv(env, "PATH", pathValue)
	hasTerm := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") && kv != "TERM=" && kv != "TERM=dumb" {
			hasTerm = true
			break
		}
	}
	if !hasTerm {
		env = setEnv(env, "TERM", "xterm-256color")
	}
	return env
}

func pathContains(pathValue, dir string) bool {
	for _, entry := range strings.Split(pathValue, ":") {
		if entry == dir {
			return true
		}
	}
	return false
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !found {
				out = append(out, prefix+value)
				found = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, prefix+value)
	}
	return out
}

// commandForStatusline runs a single non-executable script path via /bin/sh
// (provider statusLine scripts on disk are often mode 0644 and invoked with sh),
// and everything else through /bin/sh -c like Claude Code statusLine.command.
func commandForStatusline(ctx context.Context, command string) *exec.Cmd {
	fields := strings.Fields(command)
	if len(fields) == 1 {
		p := fields[0]
		if strings.HasPrefix(p, "~/") {
			if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
				p = filepath.Join(home, p[2:])
			}
		}
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 == 0 {
			return exec.CommandContext(ctx, "/bin/sh", p)
		}
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

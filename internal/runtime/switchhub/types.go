package switchhub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/platform"
)

const (
	// PopupCommand is the hidden aih-go subcommand running inside tmux popups.
	PopupCommand       = "__switch-popup"
	switchPopupCommand = PopupCommand
	defaultPopupKeyA   = "a"
	defaultPopupKeyAlt = "A"
)

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// ResolveAIGOPath finds the aih-go executable that owns __switch-popup. When
// called from aih-server (os.Executable() = aih-server), prefer the sibling
// aih-go binary in the same bin directory.
func ResolveAIGOPath() string {
	if exe, err := os.Executable(); err == nil {
		if filepath.Base(exe) == "aih-go" {
			return exe
		}
		sibling := filepath.Join(filepath.Dir(exe), "aih-go")
		if info, statErr := os.Stat(sibling); statErr == nil && !info.IsDir() {
			return sibling
		}
	}
	if path, err := exec.LookPath("aih-go"); err == nil && path != "" {
		return path
	}
	return "aih-go"
}

func buildPopupShellCommand(home, socket, session, paneID string, panePID int, reason string) string {
	return buildPopupShellCommandArgs(home, socket, session, paneID, strconv.Itoa(panePID), reason)
}

func buildPopupShellCommandArgs(home, socket, session, paneID, panePIDStr, reason string) string {
	parts := []string{
		ResolveAIGOPath(), switchPopupCommand,
		"--home", home,
		"--socket", socket,
		"--session", session,
		"--pane", paneID,
		"--pane-pid", panePIDStr,
	}
	if strings.TrimSpace(reason) != "" {
		parts = append(parts, "--reason", strings.TrimSpace(reason))
	}
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		quoted = append(quoted, shellQuote(p))
	}
	return strings.Join(quoted, " ")
}

// BuildBindingRunShell builds the run-shell -b argument for keybindings.
// tmux expands #{pane_id} / #S inside run-shell before invoking /bin/sh.
func BuildBindingRunShell(home, socket string) string {
	popupCmd := buildPopupShellCommandArgs(
		home, socket, "#S", "#{pane_id}", "#{pane_pid}", "",
	)
	inner := strings.Join([]string{
		shellQuote("tmux"), shellQuote("-L"), shellQuote(socket),
		shellQuote("display-popup"), shellQuote("-E"), shellQuote("-b"), shellQuote("rounded"),
		shellQuote("-w"), shellQuote("78%"), shellQuote("-h"), shellQuote("74%"),
		shellQuote("-T"), shellQuote("切号与会话恢复"),
		shellQuote(popupCmd),
	}, " ")
	return inner
}

func runTmux(ctx context.Context, socket string, args ...string) (string, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	full := append([]string{"-L", socket}, args...)
	cmd := exec.CommandContext(timeoutCtx, "tmux", full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return strings.TrimSpace(string(out)), fmt.Errorf("%w: %s", err, detail)
		}
		return strings.TrimSpace(string(out)), err
	}
	return strings.TrimSpace(string(out)), nil
}

// EnsureKeybinding binds prefix+a (and A when free) to the switch popup on an
// aih-tmux-* socket. Existing non-aih custom bindings are left untouched.
func EnsureKeybinding(ctx context.Context, socket, home string) bool {
	socket = strings.TrimSpace(socket)
	if socket == "" || !strings.HasPrefix(socket, "aih-tmux-") {
		return false
	}
	if strings.TrimSpace(home) == "" {
		home = strings.TrimSpace(os.Getenv("AIH_HOME_DIR"))
	}
	runShell := BuildBindingRunShell(home, socket)
	bound := false
	for _, key := range []string{defaultPopupKeyA, defaultPopupKeyAlt} {
		current, err := runTmux(ctx, socket, "list-keys", "-T", "prefix", key)
		// Unbound prefix keys exit non-zero with "unknown key"; bind those.
		if err == nil && current != "" && !strings.Contains(current, switchPopupCommand) {
			continue
		}
		if _, bindErr := runTmux(ctx, socket, "bind-key", "-T", "prefix", key, "run-shell", "-b", runShell); bindErr == nil {
			bound = true
		}
	}
	return bound
}

// StartDisplayPopup starts a tmux display-popup client process asynchronously
// without blocking the caller until the popup closes. Killing/returning the
// command lets callers tie popup lifetime to their own lifecycle.
func StartDisplayPopup(
	home, socket, session, paneID string,
	panePID int,
	clientTarget string,
	reason string,
) (*exec.Cmd, error) {
	popupCmd := buildPopupShellCommand(home, socket, session, paneID, panePID, reason)
	args := []string{
		"-L", socket, "display-popup", "-E", "-b", "rounded",
		"-w", "78%", "-h", "74%",
		"-T", "切号与会话恢复",
	}
	if strings.TrimSpace(clientTarget) != "" {
		args = append(args, "-c", clientTarget)
	}
	if strings.TrimSpace(paneID) != "" {
		args = append(args, "-t", paneID)
	}
	args = append(args, popupCmd)
	cmd := exec.Command("tmux", args...)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func popupMarkerDir(home string) string {
	return filepath.Join(home, "run", "stall-popups")
}

func popupMarkerPath(home, socket, session string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(socket) + "\x00" + strings.TrimSpace(session)))
	return filepath.Join(popupMarkerDir(home), hex.EncodeToString(sum[:8])+".json")
}

func writePopupMarker(home, socket, session string) func() {
	if strings.TrimSpace(home) == "" {
		return func() {}
	}
	dir := popupMarkerDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return func() {}
	}
	path := popupMarkerPath(home, socket, session)
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return func() {}
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return func() {}
	}
	return func() {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(os.Getpid()) {
			_ = os.Remove(path)
		}
	}
}

func IsPopupActive(home, socket, session string) bool {
	path := popupMarkerPath(home, socket, session)
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if parseErr != nil || pid <= 0 {
		return false
	}
	return platform.ProcessAlive(pid)
}

// CloseClientPopup asks tmux to close an open popup on a specific client.
func CloseClientPopup(ctx context.Context, socket, clientTarget string) {
	args := []string{"display-popup", "-C"}
	if strings.TrimSpace(clientTarget) != "" {
		args = append(args, "-c", clientTarget)
	}
	_, _ = runTmux(ctx, socket, args...)
}

func sessionToast(socket, session, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _ = runTmux(ctx, socket, "display-message", "-t", "="+session+":", fmt.Sprintf("[aih] %s", message))
}

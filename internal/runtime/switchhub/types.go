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
	PopupTitle = "切换账号"
	// PopupCommand is the hidden aih-go subcommand running inside tmux popups.
	PopupCommand       = "__switch-popup"
	OpenPopupCommand   = "__switch-popup-open"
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

func buildPopupShellCommand(home, socket, session, paneID string, panePID int, clientTarget, reason string) string {
	return buildPopupShellCommandArgs(home, socket, session, paneID, strconv.Itoa(panePID), clientTarget, reason)
}

func buildPopupShellCommandArgs(home, socket, session, paneID, panePIDStr, clientTarget, reason string) string {
	parts := []string{
		ResolveAIGOPath(), switchPopupCommand,
		"--home", home,
		"--socket", socket,
		"--session", session,
		"--pane", paneID,
		"--pane-pid", panePIDStr,
	}
	if strings.TrimSpace(clientTarget) != "" {
		parts = append(parts, "--client", strings.TrimSpace(clientTarget))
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
// tmux expands #{pane_id} / #S inside run-shell before invoking /bin/sh. The
// opener computes a compact popup size matching the live account count so a
// handful of accounts does not float in a mostly-empty 78% x 74% rectangle.
func BuildBindingRunShell(home, socket string) string {
	return buildOpenCommandArgs(home, socket, "#S", "#{pane_id}", "#{pane_pid}", "#{client_tty}")
}

func buildOpenCommandArgs(home, socket, session, paneID, panePIDStr, clientTarget string) string {
	parts := []string{
		ResolveAIGOPath(), OpenPopupCommand,
		"--home", home,
		"--socket", socket,
		"--session", session,
		"--pane", paneID,
		"--pane-pid", panePIDStr,
		"--client", clientTarget,
	}
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		quoted = append(quoted, shellQuote(p))
	}
	return strings.Join(quoted, " ")
}

// CompactPopupSize returns a snug (widthCols, heightRows) for display-popup
// based on the provider's enabled account pool size.
func CompactPopupSize(ctx context.Context, home, socket, session string) (int, int) {
	provider := resolveSessionProvider(home, socket, session)
	n := 3
	lctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	if list, err := ListAccounts(lctx, home, provider); err == nil && len(list) > 0 {
		n = len(list)
	}
	if n < 3 {
		n = 3
	}
	// Header = title + current/mode + proxy status + list caption (+ stall hint),
	// Footer = status + shortcut hint. BuildFrame pads only if len < h-2.
	headerLines := 4
	h := headerLines + n + 2
	if h < 14 {
		h = 14
	}
	if h > 34 {
		h = 34
	}
	return 92, h
}

// resolvePopupClientTarget picks the tmux client that owns a popup. An explicit
// client (for example #{client_tty} expanded by a key binding) always wins. When
// only the session is known, a sole attached client is used so display-popup
// and toasts never fall back to tmux's server-wide current client.
func resolvePopupClientTarget(ctx context.Context, socket, session, explicit string) string {
	if client := strings.TrimSpace(explicit); client != "" {
		return client
	}
	sess := strings.TrimSpace(session)
	if sess == "" {
		return ""
	}
	out, err := runTmux(ctx, socket, "list-clients", "-t", "="+sess, "-F", "#{client_tty}")
	if err != nil {
		return ""
	}
	clients := make([]string, 0, 2)
	for _, line := range strings.Split(out, "\n") {
		if value := strings.TrimSpace(line); value != "" {
			clients = append(clients, value)
		}
	}
	if len(clients) == 1 {
		return clients[0]
	}
	return ""
}

// OpenPopupDirect opens the rounded compact popup on the given client/pane and
// blocks until it closes (called from __switch-popup-open under run-shell -b).
func OpenPopupDirect(home, socket, session, paneID string, panePID int, clientTarget, reason string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	w, h := CompactPopupSize(ctx, home, socket, session)
	clientTarget = resolvePopupClientTarget(ctx, socket, session, clientTarget)
	popupCmd := buildPopupShellCommand(home, socket, session, paneID, panePID, clientTarget, reason)
	args := []string{
		"-L", socket, "display-popup", "-E", "-b", "rounded",
		"-w", strconv.Itoa(w), "-h", strconv.Itoa(h),
		"-T", PopupTitle,
	}
	if clientTarget != "" {
		args = append(args, "-c", clientTarget)
	}
	if strings.TrimSpace(paneID) != "" {
		args = append(args, "-t", paneID)
	}
	args = append(args, popupCmd)
	if err := exec.Command("tmux", args...).Run(); err != nil {
		return 1
	}
	return 0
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
		if err == nil && current != "" && !strings.Contains(current, switchPopupCommand) && !strings.Contains(current, OpenPopupCommand) {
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
	pctx, pcancel := context.WithTimeout(context.Background(), time.Second)
	w, h := CompactPopupSize(pctx, home, socket, session)
	clientTarget = resolvePopupClientTarget(pctx, socket, session, clientTarget)
	pcancel()
	popupCmd := buildPopupShellCommand(home, socket, session, paneID, panePID, clientTarget, reason)
	args := []string{
		"-L", socket, "display-popup", "-E", "-b", "rounded",
		"-w", strconv.Itoa(w), "-h", strconv.Itoa(h),
		"-T", PopupTitle,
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

func sessionToast(socket, session, clientTarget, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	args := []string{"display-message", "-d", "4000"}
	if client := strings.TrimSpace(clientTarget); client != "" {
		args = append(args, "-c", client)
	} else if sess := strings.TrimSpace(session); sess != "" {
		args = append(args, "-t", "="+sess+":")
	}
	args = append(args, fmt.Sprintf("[aih] %s", message))
	_, _ = runTmux(ctx, socket, args...)
}

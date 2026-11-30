package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/terminalui"
)

const tmuxPaneCommand = "__tmux-pane"
const maxTmuxDetailBytes = 4096
const maxTmuxResultBytes = 8 * maxTmuxDetailBytes

type tmuxExitResult struct {
	Code   int    `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Observe the child, not keystrokes: no stdin pipe, signal forwarding or PTY
// emulation. The provider keeps the pane's three terminal descriptors.
func runTmuxPane(args []string) int {
	if len(args) < 4 || os.Getenv("TMUX_PANE") == "" || !strings.HasPrefix(args[1], "aih-tmux-") || !strings.HasPrefix(args[2], "p-") {
		fmt.Fprintln(os.Stderr, "aih: invalid tmux pane invocation")
		return 1
	}
	home, socket, name := args[0], args[1], args[2]
	registry, err := persistent.NewRegistry(filepath.Join(home, "run"))
	if err != nil {
		return 1
	}
	receipt, err := registry.OpenTmuxReceipt(socket, name, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "aih:", err)
		return 1
	}
	defer receipt.Close()
	// The terminal sends signals to the foreground process group. Keep only
	// this observer alive to report the child's *actual* exit. Unlike Ignore,
	// Notify does not leave SIGINT ignored across the child's exec.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	result := runTmuxChild(args[3:])
	if result.Code != 0 && result.Code != 130 && result.Detail == "" {
		result.Detail = tmuxFailureDetail()
	}
	// No diagnostic is stored at a named path, even when the user detached.
	// All already-attached clients (including the launcher) hold their own fd.
	if err := os.Remove(receipt.Name()); err == nil {
		if err := json.NewEncoder(receipt).Encode(result); err != nil {
			fmt.Fprintln(os.Stderr, "aih: tmux result:", err)
		}
	}
	_ = registry.Remove(context.Background(), socket, name)
	return result.Code
}

func runTmuxChild(args []string) tmuxExitResult {
	exe, err := os.Executable()
	if err != nil {
		return tmuxExitResult{Code: 1, Detail: err.Error()}
	}
	child := exec.Command(exe, args...)
	child.Env = append(os.Environ(), "AIH_TMUX_WRAPPED=1")
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := child.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return tmuxExitResult{Code: 1, Detail: err.Error()}
		}
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return tmuxExitResult{Code: 128 + int(status.Signal())}
		}
		return tmuxExitResult{Code: exit.ExitCode()}
	}
	return tmuxExitResult{}
}

// Snapshot only on failure, while our pane is still alive. Do not tee or
// persist the TUI transcript (stderr itself may be the provider's TUI).
func tmuxFailureDetail() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmux", "capture-pane", "-p", "-t", os.Getenv("TMUX_PANE"), "-S", "-12")
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, 64<<10))
	_ = pipe.Close()
	waitErr := cmd.Wait()
	if readErr != nil || (len(data) == 0 && waitErr != nil) {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(terminalui.Plain(line)); line != "" {
			lines = append(lines, line)
		}
	}
	detail := strings.Join(lines[max(0, len(lines)-12):], "\n")
	if len(detail) > maxTmuxDetailBytes {
		detail = strings.ToValidUTF8(detail[len(detail)-maxTmuxDetailBytes:], "")
	}
	return detail
}

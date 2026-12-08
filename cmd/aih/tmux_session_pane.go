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
const tmuxPaneStopGrace = 8 * time.Second
const tmuxPaneKillGrace = 2 * time.Second

type tmuxExitResult struct {
	Code   int    `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Observe the child, not keystrokes: no stdin pipe or PTY emulation. The
// provider keeps the pane's three terminal descriptors, while lifecycle
// teardown signals (SIGHUP/SIGTERM from tmux kill-pane/kill-session) are
// forwarded to the child so killing a session never orphans its process tree.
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
	// The terminal sends SIGINT/SIGQUIT to the foreground process group; keep
	// this observer alive across them so we report the child's actual exit.
	// Unlike Ignore, Notify does not leave SIGINT ignored across exec.
	// SIGHUP/SIGTERM target this session leader directly on tmux kill-pane /
	// kill-session and must be forwarded to the child.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	result, terminated := runTmuxChild(args[3:], signals)
	if !terminated && result.Code != 0 && result.Code != 130 && result.Detail == "" {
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

func runTmuxChild(args []string, signals <-chan os.Signal) (tmuxExitResult, bool) {
	if sig, ok := pendingTmuxTerminationSignal(signals); ok {
		return tmuxExitResult{Code: tmuxSignalExitCode(sig)}, true
	}
	exe, err := os.Executable()
	if err != nil {
		return tmuxExitResult{Code: 1, Detail: err.Error()}, false
	}
	child := exec.Command(exe, args...)
	child.Env = append(os.Environ(), "AIH_TMUX_WRAPPED=1")
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		return tmuxExitResult{Code: 1, Detail: err.Error()}, false
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- child.Wait()
	}()

	var (
		terminated  bool
		termSent    bool
		stopTimer   *time.Timer
		stopTimerCh <-chan time.Time
		killTimer   *time.Timer
		killTimerCh <-chan time.Time
		waitErr     error
	)
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
		if killTimer != nil {
			killTimer.Stop()
		}
	}()

waitLoop:
	for {
		select {
		case waitErr = <-waitDone:
			break waitLoop
		case sig := <-signals:
			if !isTmuxTerminationSignal(sig) {
				continue
			}
			terminated = true
			if sig == syscall.SIGTERM {
				termSent = true
			}
			forwardTmuxSignal(child.Process, sig)
			if stopTimer == nil && killTimer == nil {
				stopTimer = time.NewTimer(tmuxPaneStopGrace)
				stopTimerCh = stopTimer.C
			}
		case <-stopTimerCh:
			stopTimerCh = nil
			if !termSent {
				termSent = true
				forwardTmuxSignal(child.Process, syscall.SIGTERM)
			}
			if killTimer == nil {
				killTimer = time.NewTimer(tmuxPaneKillGrace)
				killTimerCh = killTimer.C
			}
		case <-killTimerCh:
			killTimerCh = nil
			if child.Process != nil {
				_ = child.Process.Kill()
			}
		}
	}

	if waitErr != nil {
		var exit *exec.ExitError
		if !errors.As(waitErr, &exit) {
			return tmuxExitResult{Code: 1, Detail: waitErr.Error()}, terminated
		}
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return tmuxExitResult{Code: 128 + int(status.Signal())}, terminated
		}
		return tmuxExitResult{Code: exit.ExitCode()}, terminated
	}
	return tmuxExitResult{}, terminated
}

func isTmuxTerminationSignal(sig os.Signal) bool {
	return sig == syscall.SIGHUP || sig == syscall.SIGTERM
}

func pendingTmuxTerminationSignal(signals <-chan os.Signal) (os.Signal, bool) {
	for {
		select {
		case sig := <-signals:
			if isTmuxTerminationSignal(sig) {
				return sig, true
			}
		default:
			return nil, false
		}
	}
}

func tmuxSignalExitCode(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 143
}

func forwardTmuxSignal(process *os.Process, sig os.Signal) {
	if process == nil {
		return
	}
	if err := process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = process.Kill()
	}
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

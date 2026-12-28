package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/terminalui"
	"github.com/madou1217/ai_home/internal/runtime/tmuxstatus"
)

const tmuxPaneCommand = "__tmux-pane"
const maxTmuxDetailBytes = 4096
const maxTmuxResultBytes = 8 * maxTmuxDetailBytes

type tmuxExitResult struct {
	Code   int    `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Run the wrapped provider command directly inside the tmux pane's aih-go
// process instead of forking a second aih-go process. The pane session leader
// receives SIGHUP/SIGTERM directly on tmux kill-pane/kill-session, runs
// execute()'s normal signal/ptyhost/app-server cleanup, writes the exit
// receipt, and removes the registry entry in one process.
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
	defer tmuxstatus.RemoveCache(home, socket, name)
	// Resident in-pane statusline renderer: keeps sid/ctx/title live even when
	// the TUI is idle and tmux would never re-run #() jobs, and survives detach.
	stopStatusTicker := startTmuxPaneStatusTicker(home, socket, name)
	defer stopStatusTicker()
	execDirect := os.Getenv(tmuxExecModeEnv) == "1"
	var receipt *os.File
	if !execDirect {
		receipt, err = registry.OpenTmuxReceipt(socket, name, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, "aih:", err)
			return 1
		}
		defer receipt.Close()
	}

	_ = os.Setenv("AIH_TMUX_WRAPPED", "1")
	result := tmuxExitResult{Code: runMainArgs(args[3:])}
	if execDirect {
		_ = registry.Remove(context.Background(), socket, name)
		// No outer aih-go receipt reader exists in direct exec mode: hold the
		// pane open on unexpected errors while an interactive client is attached
		// so the user can read the error instead of seeing a flash-close.
		if result.Code != 0 && result.Code != 129 && result.Code != 130 && result.Code != 143 && tmuxHasAttachedClient(socket, name) {
			fmt.Fprintf(os.Stderr, "\r\n[aih] 会话异常退出 (code=%d)，按任意键关闭...", result.Code)
			waitForPaneDismiss(socket, name)
		}
		return result.Code
	}
	// 129 (SIGHUP) / 130 (SIGINT) / 143 (SIGTERM) are intentional teardown
	// signals; skip tmux capture-pane while the pane is closing.
	if result.Code != 0 && result.Code != 129 && result.Code != 130 && result.Code != 143 && result.Detail == "" {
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

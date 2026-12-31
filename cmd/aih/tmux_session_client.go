package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

func attachTmuxWithReceipt(ctx context.Context, cmd *exec.Cmd, runtime commandRuntime, socket, name string) error {
	handoffTerminalActivity()
	titleEnabled := providerTerminalTitleEnabled(runtime)
	if canExecTmuxClient(runtime, socket) && !titleEnabled {
		return execTmuxClient(cmd)
	}
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	registry, err := persistent.NewRegistry(filepath.Join(home, "run"))
	if err != nil {
		return err
	}
	if titleEnabled {
		// Keep this process alive (no exec) so it can drive outer terminal title
		// for the whole attach. Re-check title liveness on detach/session end.
		titleCtx, cancelTitle := context.WithCancel(ctx)
		stopTitle := startAttachTerminalTitle(titleCtx, runtime, home, registry, socket, name, cmd.Dir)
		defer func() {
			cancelTitle()
			stopTitle()
		}()
	}
	file, err := registry.OpenTmuxReceipt(socket, name, false)
	if errors.Is(err, os.ErrNotExist) {
		// Legacy or non-AIH panes have no result channel.
		cmd.Stdin, cmd.Stdout, cmd.Stderr = runtime.stdin, runtime.stdout, runtime.stderr
		return cmd.Run()
	}
	if err != nil {
		return err
	}
	defer file.Close()
	return runTmuxClient(ctx, cmd, runtime, registry, home, socket, name, file)
}

func runTmuxClient(ctx context.Context, cmd *exec.Cmd, runtime commandRuntime, registry *persistent.Registry, home, socket, name string, receipt *os.File) error {
	handoffTerminalActivity()
	var tmuxError bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = runtime.stdin, runtime.stdout, &tmuxError
	var attachErr error
	if useTmuxClipboard(runtime, socket) {
		attachErr = runTmuxClipboardClient(ctx, cmd, runtime, home, socket, name)
	} else {
		attachErr = cmd.Run()
	}
	if result, ok := readTmuxResult(receipt); ok {
		return result.report(runtime, socket)
	}
	// No result + live session = detached, not an instruction to kill it.
	checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	check := exec.CommandContext(checkCtx, cmd.Path, "-L", socket, "has-session", "-t", "="+name)
	var exited *exec.ExitError
	if err := check.Run(); errors.As(err, &exited) && exited.ExitCode() == 1 {
		// A detach and the child's exit may cross during has-session.
		if result, ok := readTmuxResult(receipt); ok {
			return result.report(runtime, socket)
		}
		_ = os.Remove(receipt.Name())
		_ = registry.Remove(checkCtx, socket, name)
		if attachErr == nil {
			return fmt.Errorf("tmux 会话 %s 已结束，未取得退出状态", name)
		}
	}
	if attachErr != nil && tmuxError.Len() != 0 {
		return fmt.Errorf("tmux: %s: %w", strings.TrimSpace(tmuxError.String()), attachErr)
	}
	return attachErr
}

func readTmuxResult(file *os.File) (tmuxExitResult, bool) {
	var result tmuxExitResult
	err := json.NewDecoder(io.NewSectionReader(file, 0, maxTmuxResultBytes)).Decode(&result)
	return result, err == nil
}

func (result tmuxExitResult) report(runtime commandRuntime, socket string) error {
	if result.Code == 0 {
		return nil
	}
	if result.Detail != "" {
		fmt.Fprintln(runtime.stderr, result.Detail)
	} else if result.Code != 130 {
		fmt.Fprintf(runtime.stderr, "[aih] %s 退出，状态码 %d\n", socket, result.Code)
	}
	return cliExitCode{code: result.Code}
}

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/pty"
	"github.com/madou1217/ai_home/internal/runtime/ptyhost"
	"github.com/madou1217/ai_home/internal/runtime/sshbridge"
)

func useTmuxClipboard(rt commandRuntime, socket string) bool {
	mode, _ := rt.lookupEnv("AIH_SSH_CLIPBOARD")
	return mode == "tmux" && strings.HasPrefix(socket, "aih-tmux-") && sshbridge.SupportsNegotiatedProvider(strings.TrimPrefix(socket, "aih-tmux-")) && (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && terminalWriterIsTTY(rt.stdin) && terminalWriterIsTTY(rt.stdout)
}

type tmuxClipboardOutput struct {
	mu     sync.Mutex
	target io.Writer
}

func (w *tmuxClipboardOutput) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.target.Write(b)
}

func runTmuxClipboardClient(ctx context.Context, cmd *exec.Cmd, rt commandRuntime, home, socket, name string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	output := &tmuxClipboardOutput{target: rt.stdout}
	endpoint := sshbridge.PaneEndpointID(home, socket, name)
	var pid int
	active := func(binding sshbridge.PaneBinding) bool {
		if pid <= 0 {
			return false
		}
		check, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		result, err := exec.CommandContext(check, cmd.Path, "-L", socket, "list-clients", "-F", "#{client_pid}|#{session_name}|#{pane_id}|#{pane_dead}|#{pane_in_mode}").Output()
		if err != nil {
			return false
		}
		expected := strconv.Itoa(pid) + "|" + name + "|" + binding.Pane + "|0|0"
		for _, line := range strings.Split(strings.TrimSpace(string(result)), "\n") {
			if line == expected {
				return true
			}
		}
		return false
	}
	report := func(err error) { _, _ = fmt.Fprintf(output, "\r\n[aih clipboard] %v\r\n", err) }
	relay := &sshbridge.PaneRelay{Context: ctx, Endpoint: endpoint, Active: active, Diagnostic: report}
	var worker sync.WaitGroup
	wrap := func(target io.Writer) io.Writer {
		if p, ok := target.(interface{ ProcessID() int }); ok {
			pid = p.ProcessID()
		}
		// Probe the actual receiver, then the exact attached tmux client and pane.
		// A ready signal is written outside tmux, where it cannot be swallowed.
		worker.Add(1)
		go func() {
			defer worker.Done()
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			for {
				probe, stop := context.WithTimeout(ctx, 500*time.Millisecond)
				binding, err := sshbridge.ProbePane(probe, endpoint)
				stop()
				if err == nil && active(binding) {
					relay.SetBinding(binding)
					_, _ = io.WriteString(output, sshbridge.FrameReadyMarker)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		return relay.Wrap(target)
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	_, err := ptyhost.Run(ctx, ptyhost.Config{Path: cmd.Path, Args: cmd.Args[1:], Env: env, Dir: cmd.Dir, Stdin: rt.stdin, Stdout: output, Starter: pty.NewStarter(), WrapInputWriter: wrap})
	cancel()
	worker.Wait()
	return err
}

//go:build !windows

package main

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const tmuxExecModeEnv = "AIH_TMUX_EXEC"

func canExecTmuxClient(runtime commandRuntime, socket string) bool {
	if useTmuxClipboard(runtime, socket) {
		return false
	}
	// Only replace the current process when attached directly to real OS stdio
	// descriptors (never inside unit tests or wrapped output writers).
	return runtime.stdin == os.Stdin && runtime.stdout == os.Stdout && runtime.stderr == os.Stderr
}

func execTmuxClient(cmd *exec.Cmd) error {
	if cmd == nil {
		return os.ErrInvalid
	}
	if cmd.Err != nil {
		return cmd.Err
	}
	path := cmd.Path
	if !filepath.IsAbs(path) {
		resolved, err := exec.LookPath(path)
		if err != nil {
			return err
		}
		path = resolved
	}
	if cmd.Dir != "" {
		if err := os.Chdir(cmd.Dir); err != nil {
			return err
		}
	}
	env := cmd.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	return syscall.Exec(path, cmd.Args, env)
}

func tmuxHasAttachedClient(socket, name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "-L", socket, "list-clients", "-t", "="+name, "-F", "#{client_name}").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != ""
}

// waitForPaneDismiss holds a crashed pane open until the user presses any key,
// detaches, or kills the pane/session, preventing error output from flashing away
// when no outer aih-go receipt reader is present.
func waitForPaneDismiss(socket, name string) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return
	}
	if state, err := term.MakeRaw(fd); err == nil {
		defer func() { _ = term.Restore(fd, state) }()
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)

	buf := make([]byte, 16)
	lastAttachCheck := time.Now()
	for {
		select {
		case <-signals:
			return
		default:
		}
		pfd := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		ready, err := unix.Poll(pfd, 200)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return
		}
		if ready > 0 {
			revents := pfd[0].Revents
			if revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
				return
			}
			if revents&unix.POLLIN != 0 {
				_, _ = unix.Read(fd, buf)
				return
			}
		}
		if time.Since(lastAttachCheck) >= 2*time.Second {
			lastAttachCheck = time.Now()
			if !tmuxHasAttachedClient(socket, name) {
				return
			}
		}
	}
}

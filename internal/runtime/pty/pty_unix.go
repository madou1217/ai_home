//go:build !windows

package pty

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"

	"github.com/creack/pty"
)

var ErrInvalidSpec = errors.New("pty spec invalid")

type unixStarter struct{}

type unixSession struct {
	terminal *os.File
	process  *exec.Cmd
	pgid     int
	waited   atomic.Bool
}

func (session *unixSession) ProcessID() int {
	if session == nil || session.process == nil || session.process.Process == nil {
		return 0
	}
	return session.process.Process.Pid
}

func Available() bool     { return true }
func NewStarter() Starter { return unixStarter{} }

func (unixStarter) Start(ctx context.Context, spec Spec) (Session, error) {
	if ctx == nil || spec.Path == "" || spec.Size.Rows == 0 || spec.Size.Cols == 0 {
		return nil, ErrInvalidSpec
	}
	command := exec.CommandContext(ctx, spec.Path, spec.Args...)
	command.Env = append([]string(nil), spec.Env...)
	command.ExtraFiles = append([]*os.File(nil), spec.ExtraFiles...)
	if spec.Dir != "" {
		command.Dir = spec.Dir
	}
	terminal, err := pty.StartWithSize(command, &pty.Winsize{Rows: spec.Size.Rows, Cols: spec.Size.Cols})
	if err != nil {
		return nil, err
	}
	pgid := 0
	if command.Process != nil && command.Process.Pid > 0 {
		if resolved, pgidErr := syscall.Getpgid(command.Process.Pid); pgidErr == nil && resolved > 0 {
			pgid = resolved
		} else {
			pgid = command.Process.Pid
		}
	}
	return &unixSession{terminal: terminal, process: command, pgid: pgid}, nil
}

func (session *unixSession) Read(payload []byte) (int, error) { return session.terminal.Read(payload) }
func (session *unixSession) Write(payload []byte) (int, error) {
	return session.terminal.Write(payload)
}
func (session *unixSession) Close() error {
	if session == nil || session.terminal == nil {
		return nil
	}
	return session.terminal.Close()
}
func (session *unixSession) Resize(size Size) error {
	if session == nil || session.terminal == nil || size.Rows == 0 || size.Cols == 0 {
		return ErrInvalidSpec
	}
	return pty.Setsize(session.terminal, &pty.Winsize{Rows: size.Rows, Cols: size.Cols})
}
func (session *unixSession) Wait() error {
	if session == nil || session.process == nil {
		return ErrInvalidSpec
	}
	err := session.process.Wait()
	session.waited.Store(true)
	return err
}

// Kill terminates the entire PTY process group (falling back to the single
// leader PID if no valid PGID can be resolved) so interactive child processes
// do not survive as orphans after terminal closure.
func (session *unixSession) Kill() error {
	if session == nil || session.process == nil || session.process.Process == nil {
		return ErrInvalidSpec
	}
	if session.waited.Load() {
		return os.ErrProcessDone
	}
	pid := session.process.Process.Pid
	pgid := session.pgid
	if pid > 0 {
		if livePGID, err := syscall.Getpgid(pid); err == nil && livePGID > 0 {
			pgid = livePGID
		}
	}
	if pgid > 0 {
		if err := syscall.Kill(-pgid, syscall.SIGKILL); err == nil {
			return nil
		} else if !errors.Is(err, syscall.ESRCH) {
			return session.process.Process.Kill()
		}
	}
	return session.process.Process.Kill()
}

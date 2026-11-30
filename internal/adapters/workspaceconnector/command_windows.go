//go:build windows

package workspaceconnector

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Synchronous commands and spooled jobs use runCommandProcess instead.
// Legacy ACP process creation retains its direct-process-only behavior.
func configureCommand(command *exec.Cmd) {}

// terminateCommand ends the direct process only.
func terminateCommand(command *exec.Cmd) error {
	if command == nil || command.Process == nil {
		return nil
	}
	err := command.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

// configureDetached starts the runner detached from the connector console.
func configureDetached(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200}
}

// A disk PID is not durable process identity. Windows interrupts must
// go through the owning runner's cancellation marker.
func signalRunner(pid int, force bool) error {
	return errors.New("Windows disk PID signalling disabled")
}

//go:build !windows

package commandproxy

import (
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/term"
)

func configureCancellation(cmd *exec.Cmd) {
	// Keep interactive jobs in the foreground group. Ctrl+C reaches the whole
	// group from the terminal; never signal a group shared with the parent.
	if term.IsTerminal(int(os.Stdin.Fd())) {
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 2 * time.Second
		return
	}
	// Scripts/CI may signal only AIH. Give the job and its children time to
	// clean up before forcing down any remaining members of our private group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		group := -cmd.Process.Pid
		if err := syscall.Kill(group, syscall.SIGTERM); err != nil {
			return cmd.Process.Kill()
		}
		deadline := time.Now().Add(2 * time.Second)
		for syscall.Kill(group, 0) == nil {
			if time.Now().After(deadline) {
				return syscall.Kill(group, syscall.SIGKILL)
			}
			time.Sleep(25 * time.Millisecond)
		}
		return nil
	}
}

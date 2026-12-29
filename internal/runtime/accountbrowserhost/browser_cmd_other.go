//go:build !darwin

package accountbrowserhost

import "os/exec"

func newBrowserProcessCommand(exe string, args ...string) *exec.Cmd {
	return exec.Command(exe, args...)
}

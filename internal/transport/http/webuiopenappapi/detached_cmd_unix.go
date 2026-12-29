//go:build !darwin && !windows

package webuiopenappapi

import (
	"os/exec"
	"syscall"
)

func buildDetachedCommand(spec SpawnSpec) *exec.Cmd {
	cmd := exec.Command(spec.File, spec.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

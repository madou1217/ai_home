//go:build windows

package egress

import "os/exec"

func detachPoolCore(cmd *exec.Cmd) {}

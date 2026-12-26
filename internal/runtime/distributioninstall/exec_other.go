//go:build !windows

package distributioninstall

import "os/exec"

func hideCommandWindow(*exec.Cmd) {}

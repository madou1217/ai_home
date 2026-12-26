//go:build !windows

package autostart

import "os/exec"

func hideCommandWindow(*exec.Cmd) {}

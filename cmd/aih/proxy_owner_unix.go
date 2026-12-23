//go:build !windows

package main

import (
	"os"
	"syscall"
)

// ownerProcessAlive probes a PID without delivering a signal.
func ownerProcessAlive(pid int) bool {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	// EPERM means the process exists but belongs to another user.
	return err == syscall.EPERM
}

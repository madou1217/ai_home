//go:build !darwin

package tccspawn

import "os/exec"

// Command runs the target directly on platforms without macOS TCC attribution.
func Command(exe string, args ...string) *exec.Cmd {
	return exec.Command(exe, args...)
}

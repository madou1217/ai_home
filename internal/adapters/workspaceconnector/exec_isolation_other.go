//go:build !darwin && !linux && !windows

package workspaceconnector

import (
	"context"
	"errors"
	"os/exec"
)

func trustedSandboxBinary(string) bool { return false }

func windowsSandboxLauncher() (string, error) {
	return "", errors.New("native command isolation unavailable on this platform")
}

func buildWindowsIsolatedCommand(context.Context, jobMeta, string, string, string, bool) (*exec.Cmd, error) {
	return nil, errors.New("native command isolation unavailable on this platform")
}

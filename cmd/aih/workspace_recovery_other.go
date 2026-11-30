//go:build !darwin && !linux && !windows

package main

import (
	"context"
	"errors"
)

func runWorkspaceRecovery(_ context.Context, _ []string, _ commandRuntime) error {
	return errors.New("authority-local write recovery is not supported on this platform")
}

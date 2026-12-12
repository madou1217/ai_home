//go:build !darwin && !linux && !windows

package appsessions

import (
	"context"
	"errors"
)

func inspectProcess(int) (processIdentity, error) {
	return processIdentity{}, errors.New("process identity unsupported")
}

func listProcesses(_ context.Context) ([]Process, error) {
	return nil, errors.New("process enumeration unsupported")
}

func signalProcess(context.Context, int, bool) error {
	return errors.New("process termination unsupported")
}

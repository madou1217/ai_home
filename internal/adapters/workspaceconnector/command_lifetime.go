package workspaceconnector

import (
	"errors"
	"os/exec"
)

// commandCompletion separates launch rejection, observed process exit and
// infrastructure failure. A runner must never publish terminal proof for
// an unconfirmed process family.
type commandCompletion struct {
	Started   bool
	Confirmed bool
	ExitCode  int
	Err       error
}

var errCommandTerminationUnconfirmed = errors.New("command termination not confirmed")

func runPortableCommand(cmd *exec.Cmd) commandCompletion {
	if err := cmd.Start(); err != nil {
		return commandCompletion{Confirmed: true, ExitCode: -1, Err: err}
	}
	err := cmd.Wait()
	result := commandCompletion{Started: true, Confirmed: true, Err: err}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.ExitCode = exit.ExitCode()
		result.Err = nil
	} else if err != nil {
		result.ExitCode = -1
	}
	// This is the historical direct-child wait boundary, not an assertion
	// that a non-Windows detached descendant has terminated.
	return result
}

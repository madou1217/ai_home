package workspaceconnector

import "errors"

// runner.lock is created in the private staged spool before publication.
// OS lock ownership is released automatically when the runner process exits.
const runnerLeaseName = "runner.lock"

var errRunnerLeaseHeld = errors.New("job runner lease is held")

func runnerLeaseHeld(dir string) (bool, error) {
	release, err := acquireRunnerLease(dir, true)
	if errors.Is(err, errRunnerLeaseHeld) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	release()
	return false, nil
}

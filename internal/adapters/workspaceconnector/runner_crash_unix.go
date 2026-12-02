//go:build !windows && !darwin && !linux

package workspaceconnector

// Native Unix runners still require platform-specific process-family proof.
// A released runner lease alone is not enough to claim detached descendants
// have exited, so this platform intentionally does not synthesize a receipt.
func recoverWindowsRunnerCrash(jobMeta, string) (bool, bool, error) { return false, false, nil }
func recoverNativeRunnerCrash(meta jobMeta, dir string) (bool, bool, error) {
	if meta.RunnerProtocolVersion < 1 {
		return false, false, nil
	}
	alive, err := runnerLeaseHeld(dir)
	return false, alive, err
}
func terminateWindowsRunner(string) (bool, error) { return false, errCommandTerminationUnconfirmed }

func terminateNativeRunnerFamily(meta jobMeta, dir string) (bool, error) { return false, nil }

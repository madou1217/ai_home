//go:build !windows

package workspaceconnector

// Native Unix runners still require platform-specific process-family proof.
// A released runner lease alone is not enough to claim detached descendants
// have exited, so this platform intentionally does not synthesize a receipt.
func recoverWindowsRunnerCrash(jobMeta, string) (bool, bool, error) { return false, false, nil }

func terminateWindowsRunner(string) (bool, error) { return false, errCommandTerminationUnconfirmed }

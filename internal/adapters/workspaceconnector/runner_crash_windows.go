//go:build windows

package workspaceconnector

func recoverNativeRunnerCrash(meta jobMeta, dir string) (bool, bool, error) {
	return recoverWindowsRunnerCrash(meta, dir)
}

func terminateNativeRunnerFamily(meta jobMeta, dir string) (bool, error) { return false, nil }

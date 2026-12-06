//go:build darwin || linux

package workspaceconnector

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func trustedSandboxBinary(path string) bool {
	for p := path; ; p = filepath.Dir(p) {
		i, err := os.Stat(p)
		if err != nil || i.Mode().Perm()&0022 != 0 {
			return false
		}
		st, ok := i.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 {
			return false
		}
		if p == path && (!i.Mode().IsRegular() || i.Mode().Perm()&0111 == 0) {
			return false
		}
		if filepath.Dir(p) == p {
			return true
		}
	}
}

func windowsSandboxLauncher() (string, error) {
	return "", errors.New("Windows native isolation is unavailable on this platform")
}

func buildWindowsIsolatedCommand(context.Context, jobMeta, string, string, string, bool) (*exec.Cmd, error) {
	return nil, errors.New("Windows native isolation is unavailable on this platform")
}

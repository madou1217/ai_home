//go:build !windows

package nativeterminal

import (
	"context"
	"syscall"
)

func execInner(_ context.Context, exe string, args []string, env []string, _ Runtime) (int, error) {
	return 1, syscall.Exec(exe, append([]string{exe}, args...), env)
}

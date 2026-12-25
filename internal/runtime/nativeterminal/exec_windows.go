//go:build windows

package nativeterminal

import (
	"context"
	"os/exec"
)

func execInner(ctx context.Context, exe string, args []string, env []string, rt Runtime) (int, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	cmd.Stdin = rt.Stdin
	cmd.Stdout = rt.Stdout
	cmd.Stderr = rt.Stderr
	return processExit(cmd.Run()), nil
}

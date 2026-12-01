//go:build !windows

package workspaceconnector

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func runCommandProcess(_ context.Context, cmd *exec.Cmd) commandCompletion {
	return runPortableCommand(cmd)
}

func runJobCommandProcess(_ context.Context, cmd *exec.Cmd, _ string, _ string) commandCompletion {
	return runPortableCommand(cmd)
}

const nativeCommandFamilyProof = false

func syncOwnedJobDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func publishOwnedJobStatus(from, to string) error { return os.Rename(from, to) }

func writeRunnerClaim(dir string, _ int) error { return durableJobMarker(dir, runnerClaimName, false) }

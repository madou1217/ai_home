package codexruntime

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"
)

// lsof matches the vnode of mapped executables and open resources, including
// processes launched with an alias, relative path or rewritten argv[0].
func generationReferencedByKernel(path string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-w", "-nP", "-F", "p", "+D", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if len(bytes.TrimSpace(output)) != 0 {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0 {
		return false, nil // lsof returns 1 if the directory has no open files.
	}
	return false, err
}

package sessioninventory

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
)

// Read a fresh PID-only tree after tmux identifies the panes. This avoids a
// second ps launch on the path to the writer-lock probe. No cross-scan cache.
func processChildren(ctx context.Context) map[int][]int {
	if ctx.Err() != nil {
		return nil
	}
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return psChildren(ctx)
	}
	children := make(map[int][]int)
	self, found := os.Getpid(), false
	for _, proc := range procs {
		pid, parent := int(proc.Proc.P_pid), int(proc.Eproc.Ppid)
		if pid > 0 {
			children[parent] = append(children[parent], pid)
			found = found || pid == self
		}
	}
	if !found {
		return psChildren(ctx)
	}
	return children
}

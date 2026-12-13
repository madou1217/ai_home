package sessioninventory

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
)

// Never infer ancestry from a command or environment line: both may contain
// user-supplied text. Failure leaves just the original pane PIDs to inspect.
func psChildren(ctx context.Context) map[int][]int {
	output, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		parent, parentErr := strconv.Atoi(fields[1])
		if pidErr == nil && parentErr == nil && pid > 0 {
			children[parent] = append(children[parent], pid)
		}
	}
	return children
}

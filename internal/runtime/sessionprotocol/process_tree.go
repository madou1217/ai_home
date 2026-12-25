package sessionprotocol

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func buildProcessChildren(ctx context.Context) map[int][]int {
	if runtime.GOOS == "windows" {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 || ppid < 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	return children
}

func descendantsOf(children map[int][]int, rootPID int) map[int]bool {
	if rootPID <= 0 || len(children) == 0 {
		return nil
	}
	seen := make(map[int]bool)
	queue := []int{rootPID}
	seen[rootPID] = true
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range children[cur] {
			if !seen[child] {
				seen[child] = true
				queue = append(queue, child)
			}
		}
	}
	return seen
}

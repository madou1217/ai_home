package main

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// tmuxPaneLocationForCodexThread 从写锁持有者的父链里找到承载它的
// aih __tmux-pane 进程，返回 tmux socket/session。注册表可能因为历史
// 绑定错误指向别的 thread，这条路径不依赖注册表。
func tmuxPaneLocationForCodexThread(threadID string, runtime commandRuntime) (string, string, bool) {
	for _, lockPath := range codexThreadLockPaths(runtime, threadID) {
		for _, pid := range lockHolderPIDs(lockPath) {
			if !processExists(pid) {
				continue
			}
			if socket, name, ok := tmuxPaneLocationForProcess(pid); ok {
				return socket, name, true
			}
		}
	}
	return "", "", false
}

func tmuxPaneLocationForProcess(pid int) (string, string, bool) {
	seen := make(map[int]bool)
	for current := pid; current > 1 && !seen[current]; {
		seen[current] = true
		output, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(current)).Output()
		if err != nil {
			return "", "", false
		}
		fields := strings.Fields(strings.TrimSpace(string(output)))
		if len(fields) >= 5 && fields[1] == "__tmux-pane" {
			base := strings.ToLower(filepath.Base(strings.Trim(fields[0], "\"")))
			if base == "aih" || strings.HasPrefix(base, "aih-") {
				socket := strings.TrimSpace(fields[3])
				name := strings.TrimSpace(fields[4])
				if socket != "" && name != "" {
					return socket, name, true
				}
			}
		}
		parent, parentErr := processParentPID(current)
		if parentErr != nil || parent <= 0 {
			return "", "", false
		}
		current = parent
	}
	return "", "", false
}

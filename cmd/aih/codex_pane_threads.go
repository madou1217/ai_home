package main

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// Codex 的 tmux 行必须绑定「这个 pane 当前真正打开的 thread」，不能靠
// 「同目录下最近更新的 hook state」猜：一个 TUI 可以先后打开多个 thread
// （/resume、/new），也可能长时间停在一个不再更新的 thread 上。后者会让
// ss 把真正活着的会话标成已结束，Enter 恢复时又撞上活持有者的写锁。
//
// 写锁是唯一权威映射：thread-writer-locks/<id>.lock 由该 thread 的
// Codex TUI 进程持有。这里沿 pane 的进程树读取它持有的锁。

func processTreePIDs(root int) []int {
	if root <= 0 {
		return nil
	}
	output, err := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		parent, parentErr := strconv.Atoi(fields[1])
		if pidErr != nil || parentErr != nil {
			continue
		}
		children[parent] = append(children[parent], pid)
	}
	pids := make([]int, 0, 8)
	queue := []int{root}
	seen := make(map[int]bool)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if pid <= 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		pids = append(pids, pid)
		queue = append(queue, children[pid]...)
	}
	return pids
}

// codexThreadLocksHeldByProcesses 返回给定进程集合持有的 Codex thread 写锁。
func codexThreadLocksHeldByProcesses(pids []int) map[string]bool {
	held := make(map[string]bool)
	arguments := []string{"-nP"}
	count := 0
	for _, pid := range pids {
		if pid <= 0 {
			continue
		}
		arguments = append(arguments, "-p", strconv.Itoa(pid))
		count++
	}
	if count == 0 {
		return held
	}
	arguments = append(arguments, "-Fn")
	output, err := exec.Command("lsof", arguments...).Output()
	if err != nil && len(output) == 0 {
		return held
	}
	for _, line := range strings.Split(string(output), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		path := strings.TrimSpace(strings.TrimPrefix(line, "n"))
		if !strings.HasSuffix(path, ".lock") || !strings.Contains(path, "thread-writer-locks") {
			continue
		}
		threadID := strings.TrimSuffix(filepath.Base(path), ".lock")
		if isCodexThreadID(threadID) {
			held[threadID] = true
		}
	}
	return held
}

// codexThreadForPane 用 pane 进程树实际持有的写锁确定 tmux 行对应的 thread。
// 同时持有多个 thread 时取同项目里 hook 状态最新的那个（用户最后进入的）。
func codexThreadForPane(panePID int, states []nativeStateSession, cwd string) string {
	held := codexThreadLocksHeldByProcesses(processTreePIDs(panePID))
	if len(held) == 0 {
		return ""
	}
	best := ""
	var bestAt int64
	for _, state := range states {
		if !strings.EqualFold(strings.TrimSpace(state.Provider), "codex") {
			continue
		}
		id := strings.TrimSpace(state.ID)
		if !held[id] {
			continue
		}
		if normalizeSessionProjectPath(state.CWD) != normalizeSessionProjectPath(cwd) {
			continue
		}
		if best == "" || state.LastEventAt > bestAt {
			best = id
			bestAt = state.LastEventAt
		}
	}
	if best != "" {
		return best
	}
	if len(held) == 1 {
		for id := range held {
			return id
		}
	}
	return ""
}

// tmuxPaneLocationForCodexThread 从写锁持有者的父链里找到承载它的
// aih __tmux-pane 进程，返回 tmux socket/session。注册表可能因为历史
// 绑定错误指向别的 thread，这条路径不依赖注册表。
func tmuxPaneLocationForCodexThread(threadID string, runtime commandRuntime) (string, string, bool) {
	home, err := resolveCodexHostHome(runtime)
	if err != nil || strings.TrimSpace(home) == "" {
		return "", "", false
	}
	lockPath := filepath.Join(home, providerroot.ConfigDir("codex"), "thread-writer-locks", threadID+".lock")
	for _, pid := range lockHolderPIDs(lockPath) {
		if !processExists(pid) {
			continue
		}
		if socket, name, ok := tmuxPaneLocationForProcess(pid); ok {
			return socket, name, true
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

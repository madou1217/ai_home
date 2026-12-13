package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// Codex 的 tmux 行必须绑定「这个 pane 当前真正打开的 thread」，不能靠
// 「同目录下最近更新的 hook state」猜：一个 TUI 可以先后打开多个 thread
// （/resume、/new），也可能长时间停在一个不再更新的 thread 上。后者会让
// ss 把真正活着的会话标成已结束，Enter 恢复时又撞上活持有者的写锁。
//
// 写锁是唯一权威映射：thread-writer-locks/<id>.lock 由该 thread 的
// Codex TUI 进程持有。这里沿 pane 的进程树读取它持有的锁。

// Use one process tree and a PID-tagged file list for the entire inventory.
// Seed every pane before walking descendants so nested panes own their subtree.
func codexPaneLocks(ctx context.Context, rows []persistent.SessionRow) map[int]map[string]bool {
	panes := make(map[int]int)
	var queue []int
	for _, row := range rows {
		if row.PanePID > 0 && row.Socket != "" && strings.EqualFold(strings.TrimSpace(row.Provider), "codex") {
			panes[row.PanePID] = row.PanePID
			queue = append(queue, row.PanePID)
		}
	}
	if len(queue) == 0 {
		return nil
	}
	output, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=").Output()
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
	pids := make([]string, 0, len(queue))
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		pids = append(pids, strconv.Itoa(pid))
		for _, child := range children[pid] {
			if child > 0 && panes[child] == 0 {
				panes[child] = panes[pid]
				queue = append(queue, child)
			}
		}
	}
	// NUL fields keep newlines in an unrelated filename from forging a PID.
	// lsof may return partial results when a child exits during enumeration.
	output, _ = exec.CommandContext(ctx, "lsof", "-nP", "-p", strings.Join(pids, ","), "-F0pn").Output()
	held := make(map[int]map[string]bool)
	var pane int
	for field := range strings.SplitSeq(string(output), "\x00") {
		field = strings.TrimPrefix(field, "\n")
		if pidText, ok := strings.CutPrefix(field, "p"); ok {
			pid, _ := strconv.Atoi(pidText)
			pane = panes[pid]
			continue
		}
		path, ok := strings.CutPrefix(field, "n")
		if !ok || pane == 0 || !strings.HasSuffix(path, ".lock") || filepath.Base(filepath.Dir(path)) != "thread-writer-locks" {
			continue
		}
		threadID := strings.TrimSuffix(filepath.Base(path), ".lock")
		if isCodexThreadID(threadID) {
			if held[pane] == nil {
				held[pane] = make(map[string]bool)
			}
			held[pane][threadID] = true
		}
	}
	return held
}

// codexThreadForPane 用 pane 进程树实际持有的写锁确定 tmux 行对应的 thread。
// 同时持有多个 thread 时取同项目里 hook 状态最新的那个（用户最后进入的）。
func codexThreadForPane(held map[string]bool, states []nativeStateSession, cwd string) string {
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

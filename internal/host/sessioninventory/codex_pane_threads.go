package sessioninventory

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/host/codexlocalappserver"
	"github.com/madou1217/ai_home/internal/host/codexlocks"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// Codex 的 tmux 行必须绑定「这个 pane 当前真正打开的 thread」，不能靠
// 「同目录下最近更新的 hook state」猜：一个 TUI 可以先后打开多个 thread
// （/resume、/new），也可能长时间停在一个不再更新的 thread 上。后者会让
// ss 把真正活着的会话标成已结束，Enter 恢复时又撞上活持有者的写锁。
//
// 共享后端可能是首个 pane 的子进程，却同时为其他 pane 持锁。
// 此时只能确认终端本身，不能把后端的任一 thread 归给它。
type codexPaneSnapshot struct {
	bound      map[int]string
	ambiguous  map[int]bool
	unassigned map[string]bool
	// held keeps every thread lock found inside one pane, including the ones
	// that ambiguity refused to pick. A hook-proven id that is one of these
	// threads belongs to this pane even while several locks stay open.
	held map[int]map[string]bool
}

// Seed every pane before walking descendants so nested panes own their subtree.
// Keep the PID tree separate from ps arguments and environment text.
//
// Two projections share one process tree read: the Codex-only one feeds the
// writer-lock probe, and the unfiltered one lets a harness record name the
// exact pane that owns a PID.
func paneProcessTree(
	ctx context.Context,
	rows []persistent.SessionRow,
) (paneOfPID map[int]int, codexPaneOfPID map[int]int) {
	children := processChildren(ctx)
	ownersFor := func(isPane func(persistent.SessionRow) bool) map[int]int {
		panes := make(map[int]int)
		var queue []int
		for _, row := range rows {
			if row.PanePID > 0 && row.Socket != "" && isPane(row) {
				panes[row.PanePID] = row.PanePID
				queue = append(queue, row.PanePID)
			}
		}
		if len(queue) == 0 {
			return nil
		}
		for len(queue) > 0 {
			pid := queue[0]
			queue = queue[1:]
			for _, child := range children[pid] {
				if panes[child] == 0 {
					panes[child] = panes[pid]
					queue = append(queue, child)
				}
			}
		}
		return panes
	}
	return ownersFor(func(persistent.SessionRow) bool { return true }),
		ownersFor(func(row persistent.SessionRow) bool {
			return strings.EqualFold(strings.TrimSpace(row.Provider), "codex")
		})
}

// A chat backend or a shared writer is not another terminal. Include it in
// the same bounded PID list, but never use its locks to assign a thread.
func codexPaneLocks(ctx context.Context, home string, panes map[int]int, chat map[int]bool) codexPaneSnapshot {
	snapshot := codexPaneSnapshot{bound: make(map[int]string), ambiguous: make(map[int]bool), unassigned: make(map[string]bool), held: make(map[int]map[string]bool)}
	if len(panes) == 0 && len(chat) == 0 {
		return snapshot
	}
	excluded := make(map[int]bool)
	for pid := range chat {
		excluded[pid] = true
	}
	if len(panes) > 0 {
		for _, backend := range codexlocalappserver.SharedBackends(home) {
			related := false
			for _, pid := range backend.Clients {
				if pane := panes[pid]; pane != 0 {
					snapshot.ambiguous[pane] = true
					related = true
				}
			}
			if pane := panes[backend.PID]; pane != 0 {
				snapshot.ambiguous[pane] = true
				related = true
			}
			if related && backend.PID > 0 {
				excluded[backend.PID] = true
			}
		}
	}
	pids := make([]string, 0, len(panes)+len(excluded))
	for pid := range panes {
		pids = append(pids, strconv.Itoa(pid))
	}
	for pid := range excluded {
		if panes[pid] == 0 {
			pids = append(pids, strconv.Itoa(pid))
		}
	}
	// NUL fields keep newlines in an unrelated filename from forging a PID.
	// lsof may return partial results when a child exits during enumeration.
	output, _ := exec.CommandContext(ctx, "lsof", "-nP", "-p", strings.Join(pids, ","), "-F0pn").Output()
	held := make(map[int]map[string]bool)
	owner := make(map[string]int)
	var pid int
	for field := range strings.SplitSeq(string(output), "\x00") {
		field = strings.TrimPrefix(field, "\n")
		if pidText, ok := strings.CutPrefix(field, "p"); ok {
			pid, _ = strconv.Atoi(pidText)
			continue
		}
		path, ok := strings.CutPrefix(field, "n")
		if !ok || !strings.HasSuffix(path, ".lock") || filepath.Base(filepath.Dir(path)) != "thread-writer-locks" {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(path), ".lock")
		if !codexlocks.IsThreadID(id) {
			continue
		}
		pane := panes[pid]
		if excluded[pid] || snapshot.ambiguous[pane] {
			snapshot.unassigned[id] = true
		} else if pane != 0 {
			if held[pane] == nil {
				held[pane] = make(map[string]bool)
			}
			if other := owner[id]; other != 0 && other != pane {
				snapshot.unassigned[id] = true
			}
			owner[id] = pane
			held[pane][id] = true
		}
	}
	// A single TUI may keep multiple threads open after /resume or /new.
	// Hook timestamps alone cannot determine which one is on screen.
	for pane, ids := range held {
		for id := range ids {
			if len(ids) > 1 || snapshot.unassigned[id] {
				snapshot.ambiguous[pane] = true
				snapshot.unassigned[id] = true
			} else {
				snapshot.bound[pane] = id
			}
		}
	}
	snapshot.held = held
	return snapshot
}

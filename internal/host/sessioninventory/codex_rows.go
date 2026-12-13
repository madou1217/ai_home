package sessioninventory

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/host/codexlocks"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// appendNativeCodexRows 把 Go 原生 Codex 进程对应的 state.sqlite 会话投影到 ss。
// 原生 Go 启动不创建 tmux pane；如果这里只看 TmuxSessionStore，aih ss 会错误地
// 显示为空，即使 Codex thread 和写锁都还活着。该投影只保存标题/路径/原生 id，
// 不复制消息正文；NativeOnly 让进入动作走 `aih codex resume <thread>`。
func (inv *nativeInventory) appendNativeCodexRows(ctx context.Context, rows *[]persistent.SessionRow) {
	if len(inv.codex) == 0 {
		return
	}
	managed := inv.managedIDs(*rows)
	owners := inv.owners["codex"]
	lockDirs := codexlocks.Directories(inv.home, inv.hostHome)
	known := make(map[string]bool)
	for _, row := range *rows {
		if row.Provider == "codex" && strings.TrimSpace(row.NativeID) != "" {
			known[strings.TrimSpace(row.NativeID)] = true
		}
	}
	for _, session := range inv.codex {
		if ctx.Err() != nil {
			return
		}
		id := strings.TrimSpace(session.ID)
		// ss is a live/persistent-session view, not a second Codex history
		// command. State rows without a held writer lock are historical rows.
		if id == "" || !codexlocks.IsThreadID(id) || known[id] || inv.unassigned[id] || strings.TrimSpace(session.CWD) == "" || session.Exec {
			continue
		}
		if !managed["codex\x00"+id] {
			// 没有 hook/cache/registry 记录：不是 AIH 启动的 thread，
			// 即使共享 app-server 持锁也不进入 ss。
			continue
		}
		origin, _ := codexLockOrigin(ctx, lockDirs, id)
		if origin == "" || origin == persistent.SessionOriginExternalCodex {
			// 外部 Codex 的 thread 不属于 aih ss；不杀、不投影。
			continue
		}
		updated := session.UpdatedAtMS
		if updated == 0 {
			updated = time.Now().UnixMilli()
		}
		accountRef := strings.TrimSpace(owners[id])
		*rows = append(*rows, persistent.SessionRow{
			Provider:     "codex",
			Origin:       origin,
			RuntimeScope: "native",
			Socket:       "",
			Name:         "codex-" + id[:8],
			Path:         session.CWD,
			StartPath:    session.CWD,
			Title:        compactSessionTitle(session.Title),
			NativeID:     id,
			AccountRef:   accountRef,
			Model:        strings.TrimSpace(session.Model),
			Effort:       strings.TrimSpace(session.ReasoningEffort),
			ParentID:     session.ParentID,
			Subagent:     session.Subagent,
			AgentName:    session.AgentName,
			// 写锁只证明 thread 被 Codex app-server 打开过，不等于有交互
			// CLI 在跑：0.171 的共享 app-server 会同时持有多个 thread 锁。
			// 真正在跑的会话已由进程投影标记 Live，这里只补空闲行。
			Live:             false,
			CreatedAtMS:      updated,
			LastActivityAtMS: updated,
			LastActiveAtMS:   updated,
			NativeOnly:       true,
		})
		known[id] = true
	}
}

// codexLockOrigin 判断 thread 写锁的持有者是否由 AIH 启动。
// 只有 AIH 管理的持有者才允许进入 ss；外部 Codex 的锁和会话都不属于 AIH。
func codexLockOrigin(ctx context.Context, dirs []string, threadID string) (string, []int) {
	live := make([]int, 0, 4)
	seen := make(map[int]bool, 4)
	for _, lockPath := range codexlocks.Paths(dirs, threadID) {
		info, err := os.Stat(lockPath)
		if os.IsNotExist(err) || (err == nil && info.Mode().IsRegular() && sessionLockUnused(lockPath)) {
			continue
		}
		for _, pid := range codexlocks.Holders(ctx, lockPath) {
			if !codexlocks.Exists(ctx, pid) || seen[pid] {
				continue
			}
			seen[pid] = true
			live = append(live, pid)
		}
	}
	if len(live) == 0 {
		return "", nil
	}
	for _, pid := range live {
		if !codexlocks.HasAIHAncestor(ctx, pid) {
			return persistent.SessionOriginExternalCodex, live
		}
	}
	return persistent.SessionOriginAIHNative, live
}

package sessioninventory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// HarnessProcessIDs 返回当前 provider 在宿主和各账号投影下已登记的 harness
// 进程 PID。调用方在启动新 CLI 进程前拍快照，作为无法读取进程树时的兜底：
// 不在快照里的记录只可能来自本次新启动。
func HarnessProcessIDs(home, hostHome, provider string) map[int]bool {
	records := readProviderHarnessRecords(home, hostHome, provider)
	pids := make(map[int]bool, len(records.byPID))
	for pid := range records.byPID {
		pids[pid] = true
	}
	return pids
}

// FindSpawnedHarnessProcess 在当前进程后代里查找新启动的 harness CLI 记录，
// 并通过它自己的 /api/v1/sessions/live 确认真正运行的会话 id。wantSessionID
// 非空时只接受匹配目标会话的记录。EndpointURL 来自 sessions/<pid>.json，
// 探测不携带任何凭据、只允许回环地址。
func FindSpawnedHarnessProcess(
	ctx context.Context,
	home, hostHome, provider, wantSessionID string,
	beforePIDs map[int]bool,
) (PaneHarnessProcess, bool) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if ctx == nil || ctx.Err() != nil || !publishesHarnessSessions(provider) {
		return PaneHarnessProcess{}, false
	}
	records := readProviderHarnessRecords(home, hostHome, provider)
	if len(records.byPID) == 0 {
		return PaneHarnessProcess{}, false
	}
	descendants := descendantPIDs(ctx, os.Getpid())
	for pid, record := range records.byPID {
		if ctx.Err() != nil {
			return PaneHarnessProcess{}, false
		}
		if len(descendants) > 0 {
			if !descendants[pid] {
				continue
			}
		} else if beforePIDs != nil && beforePIDs[pid] {
			continue
		}
		if strings.TrimSpace(record.EndpointURL) == "" {
			continue
		}
		if want := strings.TrimSpace(wantSessionID); want != "" &&
			record.SessionID != "" && record.SessionID != want {
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		liveID := FetchHarnessLiveSessionID(probeCtx, record.EndpointURL)
		cancel()
		if liveID == "" {
			continue
		}
		if want := strings.TrimSpace(wantSessionID); want != "" && liveID != want {
			continue
		}
		return PaneHarnessProcess{
			PID:         pid,
			SessionID:   liveID,
			EndpointURL: record.EndpointURL,
		}, true
	}
	return PaneHarnessProcess{}, false
}

func readProviderHarnessRecords(home, hostHome, provider string) harnessRecordIndex {
	config := providerroot.ConfigDir(provider)
	if config == "" {
		return harnessRecordIndex{byPID: make(map[int]harnessSessionRecord)}
	}
	dirs := make([]harnessRecordDir, 0, 4)
	seen := make(map[string]bool)
	add := func(root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		path := filepath.Join(root, filepath.FromSlash(config), "sessions")
		if seen[path] {
			return
		}
		seen[path] = true
		dirs = append(dirs, harnessRecordDir{provider: provider, path: path})
	}
	add(hostHome)
	refs := sessionread.ListProviderAccountRefs(
		sessionread.Options{AIHomeDir: home, HostHomeDir: hostHome},
		provider,
	)
	for _, ref := range refs {
		add(sessionread.ResolveAccountRuntimeDir(home, provider, ref))
	}
	return readHarnessRecords(dirs)
}

func descendantPIDs(ctx context.Context, root int) map[int]bool {
	if root <= 0 {
		return nil
	}
	children := processChildren(ctx)
	if len(children) == 0 {
		return nil
	}
	result := make(map[int]bool)
	queue := []int{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range children[pid] {
			if child <= 0 || result[child] {
				continue
			}
			result[child] = true
			queue = append(queue, child)
		}
	}
	return result
}

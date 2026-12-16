package appsessions

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
)

// ProxyControl never treats a recycled PID, a different listener, or the
// resident proxy as a temporary child owned by a desk row.
func (row Instance) ProxyControl(ctx context.Context, home string) (*proxycontrol.Client, error) {
	if row.ProxyPID == os.Getpid() || !sameGeneration(row.ProxyPID, row.ProxyStart) {
		return nil, errors.New("临时入口进程已变化")
	}
	return proxycontrol.LoadApp(ctx, home, row.ProxyPID, row.ProxyURL, row.ProxySelector)
}

func (row Instance) ProxyGone() bool {
	if row.ProxyPID <= 1 || row.ProxyPID == os.Getpid() {
		return false
	}
	identity, err := inspectProcess(row.ProxyPID)
	return err == nil && (identity.start.IsZero() || (row.ProxyStart != 0 && identity.start.UnixMicro() != row.ProxyStart))
}

// The command owns remote lease and endpoint cleanup. A bare taskkill on
// Windows can reject console processes, and /T could kill unrelated children.
// Preserve the ledger identity on any failure for the next maintenance pass.
func (store *Store) retireProxy(ctx context.Context, row Instance) bool {
	if row.ProxyGone() {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	client, err := row.ProxyControl(ctx, store.homeDir())
	if err != nil || client.StopApp(ctx) != nil {
		return row.ProxyGone()
	}
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for !row.ProxyGone() {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return true
}

const ProxyStopPending = "应用已结束，临时代理尚未确认退出，将重试回收"

// Index owners once per maintenance pass. The last consumer alone controls
// shutdown. A stale generation never releases ownership of a live replacement.
func (store *Store) reapListeners(ctx context.Context, rows []Instance, now time.Time, killed map[string]*KillResult) bool {
	type key struct {
		pid   int
		stamp int64
	}
	active := make(map[key]bool)
	pending := make(map[key][]int)
	immediate := make(map[key]bool)
	for i, row := range rows {
		if row.ProxyPID <= 0 {
			continue
		}
		k := key{row.ProxyPID, row.ProxyStart}
		if row.ActiveNow() {
			active[k] = true
			continue
		}
		pending[k] = append(pending[k], i)
		if killed[row.ID] != nil {
			immediate[k] = true
		}
	}
	changed := false
	for k, indices := range pending {
		if len(killed) > 0 && !immediate[k] {
			continue
		}
		last := rows[indices[0]]
		for _, i := range indices[1:] {
			if rows[i].ExitedAtMs > last.ExitedAtMs {
				last = rows[i]
			}
		}
		if !active[k] {
			if !immediate[k] && now.Sub(time.UnixMilli(last.ExitedAtMs)) < 3*time.Second {
				continue
			}
			if !store.retireProxy(ctx, last) {
				for _, i := range indices {
					if result := killed[rows[i].ID]; result != nil {
						result.Message = ProxyStopPending
					}
				}
				continue
			}
		}
		// When a peer still owns this generation only the exited rows detach.
		for _, i := range indices {
			rows[i].ProxyPID, rows[i].ProxyStart = 0, 0
		}
		changed = true
	}
	return changed
}

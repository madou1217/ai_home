package sessioninventory

import (
	"context"
	"errors"
	"os"
	"runtime"
	"time"

	"github.com/madou1217/ai_home/internal/host/codexlocalappserver"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

var errCurrentWindow = errors.New("cannot verify a unique live AIH tmux pane for this process")

// CurrentWindow resolves the caller and its local peers from a single fresh
// inventory. Never use the history/preview reader or a caller-supplied key.
func CurrentWindow(ctx context.Context, home string) (persistent.SessionRow, []persistent.SessionRow, error) {
	var zero persistent.SessionRow
	if runtime.GOOS == "windows" || os.Getenv("TMUX") == "" || os.Getenv("TMUX_PANE") == "" {
		return zero, nil, errCurrentWindow
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	store, err := NewStore(home)
	if err != nil {
		return zero, nil, err
	}
	rows, err := store.CollectLiveSessions(ctx)
	if err != nil {
		return zero, nil, err
	}
	// A pooled server can inherit the first pane's environment even with just
	// one lease. Check the command's own chain, not siblings or lease holders.
	// Read pool state first so a backend exiting during discovery cannot leave
	// us with an older PID tree and a newer, already reaped pool inventory.
	excluded, err := codexlocalappserver.PoolAncestryExclusions(ctx, home)
	if err != nil {
		return zero, nil, err
	}
	parents, ancestors := windowAncestry(ctx)
	if len(ancestors) == 0 {
		return zero, nil, errCurrentWindow
	}
	for pid := range ancestors {
		if excluded[pid] {
			return zero, nil, errors.New("cannot verify window identity through a pooled or starting Codex app-server")
		}
	}

	// Resolve before filtering peers: neither an environment hint nor an
	// account filter may break a tie between two ancestor panes.
	var own persistent.SessionRow
	byPID := make(map[int]int)
	byKey := make(map[string]int)
	for _, row := range rows {
		key := persistent.NativeSessionKey(row)
		if key == "" {
			continue
		}
		byPID[row.PanePID]++
		byKey[key]++
		if ancestors[row.PanePID] {
			if own.Pane != nil {
				return zero, nil, errCurrentWindow
			}
			own = row
		}
	}
	if own.Pane == nil || byKey[persistent.NativeSessionKey(own)] != 1 {
		return zero, nil, errCurrentWindow
	}
	if !matchesCurrentPane(ctx, own, parents[own.PanePID]) || parents[os.Getpid()] != os.Getppid() {
		return zero, nil, errCurrentWindow
	}

	// Live indicates attachment only. A unique live pane is addressable, but
	// its presence cannot establish how a recipient will execute the CLI.
	visible := make([]persistent.SessionRow, 0, len(rows))
	for _, row := range rows {
		key := persistent.NativeSessionKey(row)
		if byKey[key] != 1 || byPID[row.PanePID] != 1 || parents[row.PanePID] <= 1 {
			continue
		}
		if row.Pane == own.Pane || sameWindowScope(own, row) {
			visible = append(visible, row)
		}
	}
	return own, visible, ctx.Err()
}

// An unregistered but verified pane can still use its own mailbox. Two missing
// account observations on a provider-wide socket are not a shared scope.
func sameWindowScope(a, b persistent.SessionRow) bool {
	if a.Provider == "" || a.Provider != b.Provider || a.Gateway != b.Gateway ||
		a.AccountRef != b.AccountRef || a.RuntimeScope != b.RuntimeScope {
		return false
	}
	if a.Gateway {
		return a.RuntimeScope == "gateway" && a.AccountRef == ""
	}
	return a.AccountRef != "" && a.RuntimeScope == a.AccountRef
}

// Walk the kernel PID-only tree from this command, not from the pane claimed
// by TMUX_PANE. Missing links, inconsistent parents and cycles fail closed.
func windowAncestry(ctx context.Context) (map[int]int, map[int]bool) {
	parents := make(map[int]int)
	for parent, children := range processChildren(ctx) {
		for _, child := range children {
			if _, duplicate := parents[child]; duplicate {
				parents[child] = -1
			} else {
				parents[child] = parent
			}
		}
	}
	if parents[os.Getpid()] != os.Getppid() {
		return nil, nil
	}
	ancestors := make(map[int]bool)
	for pid := os.Getpid(); pid != 1; pid = parents[pid] {
		if pid <= 0 || ancestors[pid] {
			return nil, nil
		}
		ancestors[pid] = true
	}
	return parents, ancestors
}

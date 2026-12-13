// Package sessioninventory builds one inventory from tmux, native providers,
// owner records, writer locks and transcripts for both the Go server and CLI.
package sessioninventory

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// One inventory per list or picker refresh. No process, account or thread
// metadata survives into a subsequent read or a session takeover decision.
type nativeInventory struct {
	home       string
	hostHome   string
	states     []nativeStateSession
	cache      []persistent.SessionCacheEntry
	owners     map[string]map[string]string
	codex      []sessionread.CodexStateSession
	unassigned map[string]bool // open Codex threads without a unique terminal
	candidates map[string]map[string][]resolvedCandidate
}

// Reader is scoped to one host and one AIH home. Only CLI callers
// supply OnBind; the HTTP path does not write registry or picker cache files.
type Reader struct {
	Store       *persistent.TmuxSessionStore
	HostHome    string
	OnBind      func(persistent.SessionRow)
	transcripts transcriptCache
}

func NewStore(aiHomeDir string) (*persistent.TmuxSessionStore, error) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return nil, err
	}
	registry, err := persistent.NewRegistry(filepath.Join(aiHomeDir, "run"))
	if err != nil {
		return nil, err
	}
	return &persistent.TmuxSessionStore{
		AIHomeDir: aiHomeDir,
		Registry:  registry,
		Catalog:   catalog,
		Platform:  runtime.GOOS,
		Env:       os.Getenv,
	}, nil
}

func (r *Reader) options() sessionread.Options {
	return sessionread.Options{AIHomeDir: r.Store.AIHomeDir, HostHomeDir: r.HostHome}
}

// ReadAllJSON is the read-only equivalent of aih ss --list --all --json --preview.
func ReadAllJSON(ctx context.Context, home, hostHome string) ([]byte, error) {
	store, err := NewStore(home)
	if err != nil {
		return nil, err
	}
	if hostHome == "" {
		hostHome, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	reader := Reader{Store: store, HostHome: hostHome}
	// Preview encoding adds latest-message metadata from the very same
	// transcript tail. Avoid a separate pass over every file for HTTP.
	rows, err := reader.readRows(ctx, Query{})
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	if err := reader.WriteJSON(ctx, &body, rows, true); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// Query selects global listing (the zero value) or the provider picker. Scope
// runs after live projection but before adding historical rows; nil means all.
type Query struct {
	ProviderList  bool
	RefreshTitles bool
	Scope         func([]persistent.SessionRow) (bool, error)
}

func (r *Reader) Read(ctx context.Context, q Query) ([]persistent.SessionRow, error) {
	rows, err := r.readRows(ctx, q)
	if err != nil {
		return nil, err
	}
	r.transcripts.annotateLatestMessages(ctx, r.options(), rows)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *Reader) readRows(ctx context.Context, q Query) ([]persistent.SessionRow, error) {
	home, hostHome := r.Store.AIHomeDir, r.HostHome
	store := *r.Store
	if !q.ProviderList {
		store.SkipMissingSockets = true
	}
	inv := &nativeInventory{home: home, hostHome: hostHome, candidates: make(map[string]map[string][]resolvedCandidate)}
	var processes nativeProcessSnapshot
	var rows []persistent.SessionRow
	var tmuxErr error
	var paneLocks codexPaneSnapshot
	var reads probeGroup
	// Only the pane tree and the direct process snapshot are prerequisites
	// for lsof. Don't queue it behind thousands of unrelated hook records.
	reads.goProbe(func() {
		var panes map[int]int
		var probes probeGroup
		probes.goProbe(func() {
			rows, tmuxErr = store.CollectSessions(ctx)
			if tmuxErr == nil {
				panes = codexPaneProcesses(ctx, rows)
			}
		})
		probes.goProbe(func() { processes = liveNativeCLIProcesses(ctx, store.Catalog) })
		probes.wait()
		if tmuxErr == nil && ctx.Err() == nil {
			paneLocks = codexPaneLocks(ctx, home, panes, processes.chatBackends)
		}
	})
	reads.goProbe(func() { inv.owners = sessionownership.LoadAllContext(ctx, home) })
	reads.goProbe(func() { inv.states = readNativeStateSessions(ctx, home) })
	reads.goProbe(func() { inv.cache = persistent.ReadSessionCache(home, time.Now()) })
	if hostHome != "" {
		reads.goProbe(func() { inv.codex = sessionread.ListCodexStateSessionsAcrossAccounts(ctx, home, hostHome) })
	}
	reads.wait()
	if tmuxErr != nil {
		return nil, fmt.Errorf("读取持久会话失败: %w", tmuxErr)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now()
	if !q.ProviderList {
		if q.RefreshTitles {
			resolveSessionTitles(ctx, home, hostHome, rows)
		} else {
			persistent.ApplySessionCache(rows, inv.cache)
		}
	}
	inv.unassigned = paneLocks.unassigned
	// A chat or shared hook must not occupy a native CLI slot in the same cwd,
	// including the fallback path when process working directories are unreadable.
	inv.states = slices.DeleteFunc(inv.states, func(state nativeStateSession) bool {
		return state.Provider == "codex" && inv.unassigned[state.ID]
	})
	// Bind tmux first, then project native processes and only then fill gaps
	// from locks. A held lock by itself never counts as a running terminal.
	bindTmuxNativeStates(r.OnBind, inv.states, rows, paneLocks)
	inv.applyBoundNativeTitles(ctx, rows)
	inv.appendNativeProviderRows(ctx, processes, &rows)
	inv.appendNativeCodexRows(ctx, &rows)
	all := true
	if q.Scope != nil {
		var err error
		all, err = q.Scope(rows)
		if err != nil {
			return nil, err
		}
	}
	inv.appendRecentNativeSessionRows(ctx, &rows, all)
	inv.applyNativeTurnStates(rows)
	if !q.ProviderList {
		rows = FilterExternal(rows)
	}
	rows = filterDismissedSessionRows(rows, readSSDismissed(home, now))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	EnsureUniqueTitles(rows)
	if !q.ProviderList {
		SortRows(rows)
	}
	return rows, nil
}

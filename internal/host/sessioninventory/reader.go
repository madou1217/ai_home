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
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
	"github.com/madou1217/ai_home/internal/runtime/sessionprotocol"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// One inventory per list or picker refresh. No process, account or thread
// metadata survives into a subsequent read or a session takeover decision.
type nativeInventory struct {
	home         string
	hostHome     string
	states       []nativeStateSession
	cache        []persistent.SessionCacheEntry
	ownerRecords map[string]map[string]sessionownership.Record
	owners       map[string]map[string]string
	codex        []sessionread.CodexStateSession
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

// ReadWindowsJSON shares the terminal directory with Web Terminal. CLI
// pickers retain their history, but a saved row is never a live window.
func ReadWindowsJSON(ctx context.Context, home, hostHome string, directory func(context.Context) ([]persistent.SessionRow, error)) ([]byte, error) {
	return ReadWindowsJSONWithProtocol(ctx, home, hostHome, directory, nil)
}

// ReadWindowsJSONWithProtocol annotates live windows with verified native
// protocol endpoints and includes live AGY/Canonical protocol sessions.
func ReadWindowsJSONWithProtocol(
	ctx context.Context,
	home, hostHome string,
	directory func(context.Context) ([]persistent.SessionRow, error),
	protocol *sessionprotocol.Service,
) ([]byte, error) {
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
	if directory == nil {
		directory = store.CollectLiveSessions
	}
	reader := Reader{Store: store, HostHome: hostHome}
	rows, err := reader.readRows(ctx, Query{liveWindows: directory})
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	if err := reader.WriteWindowsJSON(ctx, &body, rows, protocol); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// Query selects global listing (the zero value) or the provider picker. Scope
// runs after live projection but before adding historical rows; nil means all.
type Query struct {
	liveWindows   func(context.Context) ([]persistent.SessionRow, error)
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
	// paneOfPID maps a live provider process to the pane that owns it. Both
	// the Codex lock probe and the harness PID records are matched against it.
	var paneOfPID map[int]int
	var reads probeGroup
	// Only the pane tree and the direct process snapshot are prerequisites
	// for lsof. Don't queue it behind thousands of unrelated hook records.
	reads.goProbe(func() {
		var panes map[int]int
		var probes probeGroup
		probes.goProbe(func() {
			if q.liveWindows != nil {
				snapshot, err := q.liveWindows(ctx)
				rows, tmuxErr = slices.Clone(snapshot), err
			} else {
				rows, tmuxErr = store.CollectSessions(ctx)
			}
			if tmuxErr == nil {
				paneOfPID, panes = paneProcessTree(ctx, rows)
			}
		})
		probes.goProbe(func() { processes = liveNativeCLIProcesses(ctx, store.Catalog) })
		probes.wait()
		if tmuxErr == nil && ctx.Err() == nil {
			paneLocks = codexPaneLocks(ctx, home, panes, processes.chatBackends)
		}
	})
	reads.goProbe(func() {
		records := sessionownership.LoadAllRecordsContext(ctx, home)
		inv.ownerRecords = records
		if len(records) == 0 {
			return
		}
		owners := make(map[string]map[string]string, len(records))
		for prov, bySession := range records {
			owners[prov] = make(map[string]string, len(bySession))
			for id, rec := range bySession {
				owners[prov][id] = rec.AccountRef
			}
		}
		inv.owners = owners
	})
	reads.goProbe(func() { inv.states = readNativeStateSessions(ctx, home) })
	if q.liveWindows == nil {
		reads.goProbe(func() { inv.cache = persistent.ReadSessionCache(home, time.Now()) })
	}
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
	if !q.ProviderList && q.liveWindows == nil {
		if q.RefreshTitles {
			resolveSessionTitles(ctx, home, hostHome, rows)
		} else {
			persistent.ApplySessionCache(rows, inv.cache)
		}
	}
	inv.unassigned = paneLocks.unassigned
	// A hook-bound native id is proved by this pane's own launch token. A
	// Codex app-server may hold several thread locks at once (goal/subagent
	// threads); lock ambiguity must not discard the state of the thread this
	// pane actually reports. Only truly unbound threads are dropped.
	hookBound := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.NativeIDHook {
			if id := strings.TrimSpace(row.NativeID); id != "" {
				hookBound[nativeRowKey(row.Provider, id)] = true
			}
		}
	}
	// A hook-bound id is not "shared": the multi-lock ambiguity of a Codex
	// app-server must not hide its title candidate either.
	for id := range inv.unassigned {
		if hookBound[nativeRowKey("codex", id)] {
			delete(inv.unassigned, id)
		}
	}
	// A chat or shared hook must not occupy a native CLI slot in the same cwd,
	// including the fallback path when process working directories are unreadable.
	inv.states = slices.DeleteFunc(inv.states, func(state nativeStateSession) bool {
		return state.Provider == "codex" && inv.unassigned[state.ID]
	})
	// Bind tmux first, then project native processes and only then fill gaps
	// from locks. A held lock by itself never counts as a running terminal.
	if q.liveWindows != nil {
		// Neither a previous thread cached under the same tmux name nor the
		// latest hook in a shared project identifies this particular pane.
		bindTmuxNativeStates(nil, rows, paneLocks)
	} else {
		bindTmuxNativeStates(r.OnBind, rows, paneLocks)
	}
	// The harness's own per-process record outranks any registry value: a
	// registry entry may still hold the id that a previous pane wrote.
	inv.bindHarnessPanes(ctx, rows, paneOfPID, r.OnBind)
	inv.applyBoundNativeTitles(ctx, rows)
	if processes.available || q.liveWindows == nil {
		inv.appendNativeProviderRows(ctx, processes, &rows)
	}
	if q.liveWindows == nil {
		inv.appendNativeCodexRows(ctx, &rows)
	}
	all := true
	if q.Scope != nil {
		var err error
		all, err = q.Scope(rows)
		if err != nil {
			return nil, err
		}
	}
	if q.liveWindows == nil {
		inv.appendRecentNativeSessionRows(ctx, &rows, all)
	}
	inv.applyNativeTurnStates(rows)
	if !q.ProviderList {
		rows = FilterExternal(rows)
	}
	if q.liveWindows == nil {
		rows = filterDismissedSessionRows(rows, readSSDismissed(home, now))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	EnsureUniqueTitles(rows)
	if !q.ProviderList {
		SortRows(rows)
	}
	return rows, nil
}

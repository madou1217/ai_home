package main

import (
	"context"
	"sync"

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
	owners     map[string]map[string]string
	codex      []sessionread.CodexStateSession
	candidates map[string]map[string][]resolvedCandidate
}

// Both list entry points must bind tmux rows first, then add native processes,
// and only then fill gaps from held locks. Scope selection happens afterwards.
func projectNativeSessions(ctx context.Context, runtime commandRuntime, home string, rows *[]persistent.SessionRow) *nativeInventory {
	hostHome, _ := resolveCodexHostHome(runtime)
	inv := &nativeInventory{home: home, hostHome: hostHome, candidates: make(map[string]map[string][]resolvedCandidate)}
	var processes []nativeCLIProcess
	var paneLocks map[int]map[string]bool
	var reads sync.WaitGroup
	reads.Go(func() { paneLocks = codexPaneLocks(ctx, *rows) })
	reads.Go(func() { processes = liveNativeCLIProcesses(ctx) })
	reads.Go(func() { inv.owners = sessionownership.LoadAll(home) })
	if hostHome != "" {
		reads.Go(func() { inv.codex = sessionread.ListCodexStateSessionsAcrossAccounts(ctx, home, hostHome) })
	}
	inv.states = readNativeStateSessions(home)
	reads.Wait()
	bindTmuxNativeStates(home, inv.states, *rows, paneLocks)
	inv.applyBoundNativeTitles(ctx, *rows)
	inv.appendNativeProviderRows(ctx, processes, rows)
	inv.appendNativeCodexRows(runtime, rows)
	return inv
}

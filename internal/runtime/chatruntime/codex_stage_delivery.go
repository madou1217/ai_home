package chatruntime

import (
	"context"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// Not an interrupt capability. This remembers that the canonical turn
// already had a native submission even while replacing its thread and
// clearing the old routing anchors after a context overflow.
type stageDispatchState uint8

const (
	stageFirstSubmission stageDispatchState = iota + 1
	stageMayHaveRun
)

type uncertainStageFailure struct{ error }

func (e uncertainStageFailure) Unwrap() error      { return e.error }
func (uncertainStageFailure) OutcomeUnknown() bool { return true }

// Only explicit rejection of the first turn/start rules out execution.
// Preserve diagnostic codes for operators, not raw errors on the board.
func (state stageDispatchState) localFailure(err error) error {
	if err == nil {
		return NewError("stage_native_terminal_missing", http.StatusBadGateway, map[string]any{"outcomeUnknown": true})
	}
	if e, ok := err.(*Error); ok && e.Code == "stage_native_turn_rejected" && state == stageFirstSubmission {
		return err
	}
	return uncertainStageFailure{err}
}

// A single registration on one physical connection, not the reusable thread
// name or active pointer. Retry after context overflow replaces both bindings.
type codexStageDelivery struct {
	queue        *codexRPCDispatch
	registration *codexTurnRegistration
	err          error // guarded by queue.mu
}

func (d *CodexSessionDriver) stageClient() *CodexAppServerClient {
	if !stageOwnedSession(d.session) {
		return nil
	}
	client, _ := d.client.(*CodexAppServerClient)
	return client
}

// Start holding this registration before sending turn/start (or resuming a
// crashed run). Reconnect already has an independent gated dispatcher. Never
// wait for recovery here: this can run inside the old dispatcher's callback.
func (d *CodexSessionDriver) holdStageDelivery(ctx context.Context, active *codexActiveTurn, threadID string) (context.Context, *codexStageDelivery, error) {
	c := d.stageClient()
	if c == nil {
		return ctx, nil, nil
	}
	active.mu.Lock()
	handle := active.binding
	current := !active.cleaned && !active.settled && handle != nil && handle.threadID == threadID && handle.client == c
	active.mu.Unlock()
	if !current {
		return ctx, nil, stageControlMismatch()
	}
	pinned, err := c.pinPublishedConnection(ctx, handle)
	if err != nil {
		return ctx, nil, err
	}
	cmd := pinned.Value(codexRPCConnectionKey{}).(*exec.Cmd)
	c.mu.Lock()
	queue := c.dispatch
	c.mu.Unlock()
	if queue == nil || queue.cmd != cmd {
		return ctx, nil, stageControlMismatch()
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	reg := handle.registration
	if queue.stopped || !reg.active.Load() || queue.awaitingAnchor[reg] != nil {
		return ctx, nil, stageControlMismatch()
	}
	if queue.awaitingAnchor == nil {
		queue.awaitingAnchor = make(map[*codexTurnRegistration]*codexStageDelivery)
	}
	g := &codexStageDelivery{queue: queue, registration: reg}
	queue.awaitingAnchor[reg] = g
	return pinned, g, nil
}

// Bound both the slowest submitter and all unconfirmed frames together.
// Leave room for already-running conversations in the same shared queue.
func (g *codexStageDelivery) reserveLocked(size int) bool {
	if g.err != nil {
		return false
	}
	q := g.queue
	var count, bytes, held, total int
	for i := 0; i < q.count; i++ {
		e := &q.entries[(q.head+i)%codexDispatchCapacity]
		if pending := q.awaitingAnchor[e.registration]; pending != nil && pending.err == nil {
			held++
			total += e.bytes
		}
		if e.registration == g.registration {
			count++
			bytes += e.bytes
		}
	}
	if count < codexDispatchCapacity/4 && bytes+size <= codexDispatchByteLimit/4 &&
		held < 3*codexDispatchCapacity/4 && total+size <= 3*codexDispatchByteLimit/4 {
		return true
	}
	g.failLocked("stage_native_delivery_overflow")
	return false
}

func (g *codexStageDelivery) failLocked(code string) {
	g.err = NewError(code, http.StatusServiceUnavailable, map[string]any{"outcomeUnknown": true})
	g.registration.active.Store(false)
	g.queue.ready.Signal()
}

func (q *codexRPCDispatch) expireStageDeliveries() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, g := range q.awaitingAnchor {
		if g.err == nil {
			g.failLocked("stage_native_delivery_timeout")
		}
	}
	clear(q.awaitingAnchor)
	// A gate may have already exhausted its budget before EOF. In that
	// case failLocked did not run again, but the stop condition changed.
	q.ready.Signal()
}

// A stop RPC can fail after turn/completed entered the queue, but before
// the worker has published it. Only the recovery caller waits, never the
// dispatcher. This cancelled run cannot initiate a replacement turn.
func (g *codexStageDelivery) stoppedDuringRecovery(active *codexActiveTurn) bool {
	if g == nil || active.isSettled() {
		return active.isSettled()
	}
	active.mu.Lock()
	same := active.binding != nil && active.binding.registration == g.registration && active.cancelRequested
	active.mu.Unlock()
	if !same {
		return false
	}
	timer := time.NewTimer(defaultCodexRecoveryCleanupTimeout)
	defer timer.Stop()
	select {
	case <-active.settledCh:
		return true
	case <-timer.C:
		return active.isSettled()
	}
}

// Failed/ambiguous submissions cannot execute early tool requests. Detach
// those entries so the original worker rejects requests on their own pipe.
func (g *codexStageDelivery) release(confirmed bool) error {
	if g == nil {
		return nil
	}
	q := g.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.awaitingAnchor[g.registration] != g {
		return g.err
	}
	if !confirmed {
		for i := 0; i < q.count; i++ {
			entry := &q.entries[(q.head+i)%codexDispatchCapacity]
			if entry.registration == g.registration {
				entry.registration = nil
			}
		}
	}
	delete(q.awaitingAnchor, g.registration)
	q.ready.Signal()
	return g.err
}

func stageStartUnknown(err error) error {
	unknown := NewErrorWithMessage("codex_turn_start_outcome_unknown", http.StatusBadGateway, "无法确认原回合的执行结果，请先核对实际结果。", map[string]any{"outcomeUnknown": true})
	unknown.Cause = err
	return unknown
}

// A normal continuation must never add input to an already active turn.
func checkStageIdleThread(result map[string]any) error {
	thread := asMap(result["thread"])
	status := asMap(thread["status"])
	if status["type"] != "idle" && status["type"] != "notLoaded" {
		return NewError("stage_native_thread_not_idle", http.StatusConflict, nil)
	}
	return nil
}

// Only a durable ACK or uniquely recovered history is authoritative. The
// first turn/started notification is not proof of which turn was submitted.
func (d *CodexSessionDriver) acceptsStageFrame(active *codexActiveTurn, msg CodexJSONRPCMessage, request bool) bool {
	c := d.stageClient()
	if c == nil {
		return true
	}
	active.mu.Lock()
	h := active.binding
	live := h != nil && !active.cleaned && !active.settled && (!request || !active.cancelRequested)
	active.mu.Unlock()
	if !live || h.registration != msg.registration || msg.Context == nil || msg.Params["threadId"] != h.threadID {
		return false
	}
	cmd, _ := msg.Context.Value(codexRPCConnectionKey{}).(*exec.Cmd)
	c.mu.Lock()
	owned := cmd != nil && h.registration.cmd == cmd && h.registration.active.Load()
	if request {
		owned = owned && c.cmd == cmd && c.connected && c.bindings[h.threadID] == h.registration
	}
	c.mu.Unlock()
	if !owned {
		return false
	}
	active.anchorMu.Lock()
	thread, native := active.nativeThreadId, active.persistedNativeTurnId
	active.anchorMu.Unlock()
	if thread != h.threadID {
		return false
	}
	if native == "" {
		// A compact/start response has no turn id. Only wake a separate waiter;
		// never project this pre-submission signal into the new turn's timeline.
		if !request && msg.Method == "thread/compacted" && strings.TrimSpace(asString(msg.Params["turnId"])) != "" {
			d.bridge.resolveCompactionWaiters(thread, nil)
		}
		return false
	}
	id, present := msg.Params["turnId"]
	if present && id != native {
		return false
	}
	if request {
		return present && msg.ID != nil
	}
	switch msg.Method {
	case "turn/started", "turn/completed":
		return asMap(msg.Params["turn"])["id"] == native
	case "serverRequest/resolved":
		// No turnId on this notification. The live private envelope supplies it.
		requestID := msg.Params["requestId"]
		key, err := NativeInteractionID("codex", d.session.SessionID, thread, asString(requestID))
		if err != nil {
			return false
		}
		env := d.bridge.LookupEnvelope(key)
		return env != nil && env.Context != nil && env.Context.Value(codexRPCConnectionKey{}) == cmd &&
			env.NativeThreadID == thread && env.NativeRequest["turnId"] == native && canonicalRPCIDKey(env.RequestID) == canonicalRPCIDKey(requestID)
	default:
		return present
	}
}

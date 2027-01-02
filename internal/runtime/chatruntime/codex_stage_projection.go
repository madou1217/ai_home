package chatruntime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// A queued notification retains its authenticated delivery generation. Never
// take a fresh anchor from the driver after waiting behind earlier tool items.
type stageProjection struct {
	session        *Session
	registration   *codexTurnRegistration
	thread, native string
}

func (w *stageProjection) matches(current *Session, draft EventDraft) bool {
	if current == nil || w.thread == "" || w.native == "" || draft.TurnID == "" || draft.RunID == "" ||
		current.ActiveTurn == nil || matchStageClaim(current, w.session) != nil {
		return false
	}
	a, b := current.ActiveTurn, current.RuntimeBinding
	obs, _ := b["requirementStageObserved"].(map[string]any)
	return draft.Source.Provider == "codex" && draft.Source.RuntimeID == "codex:"+current.ExecutionAccountRef &&
		a.TurnID == draft.TurnID && a.RunID == draft.RunID && a.NativeTurnID == w.native &&
		b["stageCanonicalTurnId"] == a.TurnID && b["stageNativeTurnId"] == w.native && b["nativeSessionId"] == w.thread &&
		obs["turnId"] == a.TurnID && obs["threadId"] == w.thread && obs["accountRef"] == current.ExecutionAccountRef
}

// Only waiting for a lock is repeatable. No abandoned goroutine can acquire
// the lock or append an event after the original dispatch has returned.
func lockStageProjection(ctx context.Context, mu *sync.Mutex) error {
	if mu.TryLock() {
		return nil
	}
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if mu.TryLock() {
				return nil
			}
		}
	}
}

const (
	stageLockBudget  = 7 * time.Second
	stageWriteBudget = sqliteBusyTimeoutMS*time.Millisecond + time.Second
)

type stageDispatchKey struct{}

// A registration can survive a reconnect, but its sending pipe cannot.
// Never wait for the RPC mutex while holding the writer or session lock.
func (w *stageProjection) sameDelivery(ctx context.Context) bool {
	d, _ := ctx.Value(stageDispatchKey{}).(*codexRPCDispatch)
	if d == nil || d.client == nil || d.cmd == nil || ctx.Value(codexRPCConnectionKey{}) != d.cmd {
		return false
	}
	c := d.client
	// The delivery owner may briefly hold the client mutex while reading or
	// writing another notification. A transient contention is not a changed
	// delivery: wait a bounded moment instead of abandoning a busy retry.
	if !c.mu.TryLock() {
		deadline := time.Now().Add(100 * time.Millisecond)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for !c.mu.TryLock() {
			select {
			case <-ctx.Done():
				return false
			case <-tick.C:
				if time.Now().After(deadline) {
					return false
				}
			}
		}
	}
	defer c.mu.Unlock()
	return c.dispatch == d && c.cmd == d.cmd && c.connected && c.ready && !c.closed && !c.retiring && c.recovery == nil &&
		c.bindings[w.thread] == w.registration && w.registration.active.Load() && w.registration.cmd == d.cmd
}

// Session/DB locks and any re-acquisition share one deadline. BEGIN can
// use unspent lock time, but never reset the overall deadline on retry.
func (p *PublishingStore) appendStageProjection(ctx context.Context, sid string, draft EventDraft, w *stageProjection) error {
	timing := newStageProjectionTiming()
	wait, stop := context.WithDeadline(ctx, timing.started.Add(stageLockBudget))
	defer stop()
	var q *sessionDeliveryQueue
	err := func() error {
		mu := p.sessionLock(sid)
		if err := lockStageProjection(wait, mu); err != nil {
			return err
		}
		defer mu.Unlock()
		db := p.store.db
		prepared, err := w.prepareToolOwners(wait, db, sid, draft, &timing)
		if err != nil {
			return err
		}
		deadline, _ := wait.Deadline()
		var generation uint64
		var busy error
		backoff := 10 * time.Millisecond
		for {
			timing.enter("database")
			if err := lockStageProjection(wait, &db.mu); err != nil {
				return err
			}
			if wait.Err() != nil || time.Until(deadline) <= 0 {
				db.mu.Unlock()
				return context.DeadlineExceeded
			}
			if busy == nil {
				generation = db.generation
			} else if generation != db.generation || !w.sameDelivery(ctx) {
				db.mu.Unlock()
				return busy
			}
			var retry bool
			var err error
			q, retry, err = p.writeStageProjectionLocked(ctx, sid, draft, w, &timing, busy, prepared)
			if !retry || time.Until(deadline) <= backoff || !w.sameDelivery(ctx) {
				return err
			}
			busy = err
			prepared = nil
			timing.busy++
			timing.enter("reacquire")
			if !waitStageWriter(wait, backoff) {
				return err
			}
			backoff = min(2*backoff, 100*time.Millisecond)
		}
	}()
	if err != nil {
		w.registration.owners.Store(nil)
		return stageProjectionError(err, timing)
	}
	p.drain(q)
	return nil
}

// Allow the unused part of the lock budget only on the original delivery.
// Inside the original write window a tail frame received before EOF is valid.
func (w *stageProjection) checkWriter(ctx context.Context, limit time.Time, busy error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 0 {
		return context.DeadlineExceeded
	}
	if (busy != nil || time.Until(limit) <= 0) && !w.sameDelivery(ctx) {
		if busy != nil {
			return busy
		}
		return context.DeadlineExceeded
	}
	return nil
}

// Take ownership of db.mu and release it before any backoff. Keep the session
// lock across attempts so no subsequent frame can overtake this one.
func (p *PublishingStore) writeStageProjectionLocked(ctx context.Context, sid string, draft EventDraft, w *stageProjection, timing *stageProjectionTiming, busy error, prepared *stageToolOwners) (*sessionDeliveryQueue, bool, error) {
	db := p.store.db
	defer db.mu.Unlock()
	// BeginTx owns its context through Commit. A slow successful BEGIN must
	// not hand an already cancelled transaction to the identity read.
	txn, cancel := context.WithDeadline(ctx, timing.started.Add(stageLockBudget+stageWriteBudget))
	defer cancel()
	priorLimit := time.Now().Add(stageWriteBudget)
	write := txn
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	receipt := appendReceipt{timing: timing}
	var next *stageToolOwners
	retry, err := db.withStageWriterLocked(txn, timing, func(tx *sql.Tx) (err error) {
		// Freeze before withStageWriterLocked unwinds a failed callback. Time spent
		// rolling back must not be attributed to the last operation.
		defer func() {
			if err != nil {
				timing.failedAt = time.Now()
			}
		}()
		// Keep the tighter deadline through Commit, not just through the
		// callback. Cancelling txn before withStageWriterLocked returns would roll back.
		var stop context.CancelFunc
		write, stop = context.WithTimeout(txn, stageWriteBudget)
		disarm := context.AfterFunc(write, cancel)
		release = func() { disarm(); stop() }
		if err := w.checkWriter(write, priorLimit, busy); err != nil {
			return err
		}
		timing.enter("identity")
		current, err := p.store.Sessions.requireTx(write, tx, sid)
		if err != nil {
			return err
		}
		if !w.registration.active.Load() || !w.matches(current, draft) {
			return stageControlMismatch()
		}
		if err := w.checkWriter(write, priorLimit, busy); err != nil {
			return err
		}
		receipt.verifiedStage = true
		timing.enter("ownership")
		owners, err := w.takeToolOwners(write, tx, db, current, draft, prepared)
		if err != nil {
			return err
		}
		var guard *ToolHistoryIntegrityGuard
		if owners != nil {
			guard = owners.guard
		}
		ev, err := p.store.Events.appendRecordingInTx(write, tx, sid, draft, true, guard, &receipt)
		if err != nil {
			return err
		}
		timing.enter("owner_stamp")
		next, err = owners.afterAppend(write, tx, ev)
		if err != nil {
			return err
		}
		if err := w.checkWriter(write, priorLimit, busy); err != nil {
			return err
		}
		timing.enter("commit")
		return nil
	})
	if err != nil {
		// database/sql can finish rollback on deadline before Commit is called.
		if (errors.Is(err, sql.ErrTxDone) || errors.Is(err, context.Canceled)) && write.Err() != nil {
			err = write.Err()
		}
		return nil, retry, err
	}
	if next != nil && w.registration.active.Load() {
		w.registration.owners.Store(next)
	}
	return p.enqueueCommitted(sid, receipt.events), false, nil
}

// Busy can be immediate or an extended result, not necessarily a deadline.
// Neither class justifies sending a command again, even during Commit.
func stageDatabaseBusy(err error) bool {
	var dbErr *sqlite.Error
	return errors.As(err, &dbErr) && (dbErr.Code()&0xff == sqlite3.SQLITE_BUSY || dbErr.Code()&0xff == sqlite3.SQLITE_LOCKED)
}

func stageProjectionError(err error, timing stageProjectionTiming) error {
	code, reason, status := "stage_projection_timeout", "写入超时", http.StatusGatewayTimeout
	if stageDatabaseBusy(err) {
		code, reason, status = "stage_projection_busy", "数据库忙", http.StatusServiceUnavailable
	} else if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	message := fmt.Sprintf("阶段时间线%s（%s），原生执行结果待核对，勿重试", reason, timing.summary())
	return NewErrorWithMessage(code, status, message, map[string]any{"outcomeUnknown": true})
}

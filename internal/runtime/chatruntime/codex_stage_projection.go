package chatruntime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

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

// A live stage projection is not cleanup. Waiting for the per-session and
// process locks must not consume SQLite's entire busy timeout. Keep a separate
// bounded transaction, allowing a second of headroom after busy_timeout.
func (p *PublishingStore) appendStageProjection(ctx context.Context, sid string, draft EventDraft, w *stageProjection) error {
	timing := newStageProjectionTiming()
	var q *sessionDeliveryQueue
	receipt := appendReceipt{timing: &timing}
	err := func() error {
		wait, stop := context.WithTimeout(ctx, 7*time.Second)
		defer stop()
		mu := p.sessionLock(sid)
		if err := lockStageProjection(wait, mu); err != nil {
			return err
		}
		defer mu.Unlock()
		timing.enter("database")
		db := p.store.db
		if err := lockStageProjection(wait, &db.mu); err != nil {
			return err
		}
		defer db.mu.Unlock()
		if err := wait.Err(); err != nil {
			return err
		}
		timing.enter("begin")
		write, cancel := context.WithTimeout(ctx, sqliteBusyTimeoutMS*time.Millisecond+time.Second)
		defer cancel()
		var next *stageToolOwners
		err := db.withTxLocked(write, func(tx *sql.Tx) (err error) {
			// Freeze before withTxLocked unwinds a failed callback. Time spent
			// rolling back must not be attributed to the last operation.
			defer func() {
				if err != nil {
					timing.failedAt = time.Now()
				}
			}()
			timing.enter("identity")
			current, err := p.store.Sessions.requireTx(write, tx, sid)
			if err != nil {
				return err
			}
			if !w.registration.active.Load() || !w.matches(current, draft) {
				return stageControlMismatch()
			}
			receipt.verifiedStage = true
			timing.enter("ownership")
			owners, err := w.takeToolOwners(write, tx, db, current, draft)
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
			timing.enter("commit")
			return nil
		})
		if err == nil {
			if next != nil && w.registration.active.Load() {
				w.registration.owners.Store(next)
			}
			q = p.enqueueCommitted(sid, receipt.events)
		}
		// database/sql can finish rollback on deadline before Commit is called.
		if errors.Is(err, sql.ErrTxDone) && write.Err() != nil {
			return write.Err()
		}
		return err
	}()
	if err != nil {
		w.registration.owners.Store(nil)
		return stageProjectionError(err, timing)
	}
	p.drain(q)
	return nil
}

// Busy can be immediate or an extended result, not necessarily a deadline.
// Neither class justifies sending a command again, even during Commit.
func stageProjectionError(err error, timing stageProjectionTiming) error {
	var dbErr *sqlite.Error
	code, reason, status := "stage_projection_timeout", "写入超时", http.StatusGatewayTimeout
	if errors.As(err, &dbErr) && (dbErr.Code()&0xff == sqlite3.SQLITE_BUSY || dbErr.Code()&0xff == sqlite3.SQLITE_LOCKED) {
		code, reason, status = "stage_projection_busy", "数据库忙", http.StatusServiceUnavailable
	} else if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	message := fmt.Sprintf("阶段时间线%s（%s），原生执行结果待核对，勿重试", reason, timing.summary())
	return NewErrorWithMessage(code, status, message, map[string]any{"outcomeUnknown": true})
}

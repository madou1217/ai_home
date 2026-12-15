package chatruntime

import (
	"context"
	"database/sql"
	"net/http"
)

// StageSnapshot is the lifecycle evidence used by the stage watchdog. It
// deliberately cannot attest that the queue, interactions or actor are idle.
type StageSnapshot struct {
	SessionID  string
	ThroughSeq int64
	ActiveTurn *ActiveTurn
	FailedTurn *FailedTurn
}

// ReadStageSnapshot rechecks the caller's claim and reads the event boundary
// and failure in one SQLite view. Do not rebuild a display timeline to poll a
// stage: terminal evidence comes from the submitted run's own event window.
func (s *Store) ReadStageSnapshot(ctx context.Context, original *Session) (*StageSnapshot, error) {
	return s.readStageSnapshot(ctx, original, false)
}

// ReadHeldStageSnapshot is stricter than a progress poll. A hold must still be
// on the same idle boundary with no pending work. It does not replace the
// mailbox and native checks in InspectHeldStage.
func (s *Store) ReadHeldStageSnapshot(ctx context.Context, original *Session) (*StageSnapshot, error) {
	snap, err := s.readStageSnapshot(ctx, original, true)
	if err != nil {
		return nil, heldStageReadError(err)
	}
	return snap, nil
}

// Tag only store reads, never a native RPC or an ambiguous tool outcome.
// A missing or mismatched owner is a conflict, not a storage outage.
func heldStageReadError(err error) error {
	if issue, ok := AsRuntimeError(err); ok {
		// chat_database_session_reserved is also a 409, but says nothing
		// about ownership or the contents of the held receipt.
		switch issue.Code {
		case "requirement_stage_turn_mismatch", "requirement_stage_pending_work", "chat_session_identity_mismatch", "chat_session_not_found":
			return err
		}
	}
	failure := NewError("requirement_stage_read_unavailable", http.StatusServiceUnavailable, nil)
	failure.Cause = err
	return failure
}

func (s *Store) readStageSnapshot(ctx context.Context, original *Session, held bool) (*StageSnapshot, error) {
	if requirementStage(original) == nil {
		return nil, stageControlMismatch()
	}
	var snap StageSnapshot
	err := s.db.withRead(ctx, func(db *sql.DB) error {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		current, err := s.Sessions.requireTx(ctx, tx, original.SessionID)
		if err != nil {
			return err
		}
		if err := matchStageClaim(current, original); err != nil {
			return err
		}
		// Ordinary progress may advance the cursor. A replacement native thread
		// or a new hold must instead be observed with a fresh stageRecords read.
		if current.LastEventSeq < original.LastEventSeq || current.State != original.State ||
			!CanonicalJSONEquals(current.Policy["queueControl"], original.Policy["queueControl"]) {
			return stageControlMismatch()
		}
		for _, k := range []string{"nativeSessionId", "stageCanonicalTurnId", "stageNativeTurnId", "requirementStageObserved"} {
			if !CanonicalJSONEquals(current.RuntimeBinding[k], original.RuntimeBinding[k]) {
				return stageControlMismatch()
			}
		}
		if held {
			if current.State != "idle" || current.ActiveTurn != nil || original.ActiveTurn != nil || current.LastEventSeq != original.LastEventSeq {
				return stageControlMismatch()
			}
			// Same active states as Queue.List(..., true) and Interactions.ListActive.
			// Inspect existence only: never materialize queued prompts or tool payloads.
			var pending bool
			err := tx.QueryRowContext(ctx, `
				SELECT EXISTS (SELECT 1 FROM chat_runtime_queue
					WHERE session_id = ? AND state IN ('queued', 'leased', 'running'))
				OR EXISTS (SELECT 1 FROM chat_runtime_interactions
					WHERE session_id = ? AND state IN ('pending', 'resolving'))
			`, current.SessionID, current.SessionID).Scan(&pending)
			if err != nil {
				return err
			}
			if pending {
				return NewError("requirement_stage_pending_work", http.StatusConflict, nil)
			}
		}
		lookup, err := s.FailedTurns.readWithQuerier(ctx, tx, current.SessionID)
		if err != nil {
			return err
		}
		snap.SessionID, snap.ThroughSeq, snap.ActiveTurn = current.SessionID, current.LastEventSeq, current.ActiveTurn
		if lookup != nil {
			snap.FailedTurn = lookup.Failure
		}
		return tx.Commit()
	})
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

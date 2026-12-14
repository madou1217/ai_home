package chatruntime

import (
	"context"
	"database/sql"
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

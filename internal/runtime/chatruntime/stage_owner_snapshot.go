package chatruntime

import (
	"context"
	"database/sql"
	"os/exec"
)

func stageOwnerPipe(ctx context.Context, draft EventDraft) *exec.Cmd {
	item, _ := draft.Payload["item"].(map[string]any)
	if _, tool := toolIntegrityKinds[asString(item["kind"])]; tool {
		switch draft.Type {
		case "timeline.item.started", "timeline.item.updated", "timeline.item.completed":
			pipe, _ := ctx.Value(codexRPCConnectionKey{}).(*exec.Cmd)
			return pipe
		}
	}
	return nil
}

func (c *stageToolOwners) matches(db *Database, sid, account string, pipe *exec.Cmd, w *stageProjection, draft EventDraft, seq int64, stamp stageOwnerStamp) bool {
	return c != nil && c.guard.db == db && c.guard.sessionID == sid && c.pipe == pipe &&
		c.account == account && c.thread == w.thread && c.native == w.native &&
		c.turn == draft.TurnID && c.run == draft.RunID && c.seq == seq && c.stamp == stamp
}

// The caller holds the session lock, NOT the database lock. Read the stamp
// on the writer before opening a fresh WAL snapshot. Its counters must never
// be compared with counters on the reader. A concurrent change invalidates
// the hint at writer admission, even if the session sequence did not move.
func (w *stageProjection) prepareToolOwners(ctx context.Context, db *Database, sid string, draft EventDraft, timing *stageProjectionTiming) (*stageToolOwners, error) {
	old := w.registration.owners.Swap(nil)
	pipe := stageOwnerPipe(ctx, draft)
	if pipe == nil || w.session == nil || sid != w.session.SessionID || !w.registration.active.Load() {
		return nil, nil
	}
	timing.enter("database")
	if err := lockStageProjection(ctx, &db.mu); err != nil {
		return nil, err
	}
	var reader *sql.DB
	var seq int64
	var stamp stageOwnerStamp
	err := func() error {
		defer db.mu.Unlock()
		if db.closed || db.reserved || db.directory == nil {
			return nil
		}
		timing.enter("owner_probe")
		conn, err := db.sqlDB.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := conn.QueryRowContext(ctx, `SELECT last_event_seq FROM chat_runtime_sessions WHERE session_id=?`, sid).Scan(&seq); err != nil {
			return err
		}
		if seq < minStageOwnerEvents {
			return nil
		}
		if _, err := conn.ExecContext(ctx, stageOwnerMarker); err != nil {
			return err
		}
		stamp, err = readStageOwnerStamp(ctx, conn)
		if err != nil || len(stamp.connection) != 32 || stamp.changes < 0 || old.matches(db, sid, w.session.ExecutionAccountRef, pipe, w, draft, seq, stamp) {
			return err
		}
		reader = db.directory
		db.directoryReads.Add(1)
		return nil
	}()
	if err != nil || reader == nil {
		return old, err
	}
	defer db.directoryReads.Done()
	timing.enter("owner_snapshot")
	guard := newToolHistoryIntegrityGuard(db, sid)
	if err := readRegisteredSnapshot(ctx, reader, func(tx *sql.Tx) error {
		return guard.loadPersistedOwners(ctx, tx, false)
	}); err != nil {
		return nil, err
	}
	return &stageToolOwners{guard: guard, pipe: pipe, account: w.session.ExecutionAccountRef,
		thread: w.thread, native: w.native, turn: draft.TurnID, run: draft.RunID, seq: seq, stamp: stamp}, nil
}

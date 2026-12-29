package chatruntime

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"
)

// Caller holds db.mu. Pin just one connection: the default SQLite busy
// handler sleeps inside BEGIN IMMEDIATE and can outlive our Go deadline.
// Only a BUSY/LOCKED result from BeginTx itself can permit another attempt.
func (db *Database) withStageWriterLocked(ctx context.Context, timing *stageProjectionTiming, fn func(*sql.Tx) error) (retry bool, err error) {
	if db.closed {
		return false, NewError("chat_database_closed", 410, nil)
	}
	if db.reserved {
		return false, NewError("chat_database_session_reserved", 409, nil)
	}
	timing.enter("connection")
	conn, err := db.sqlDB.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var previous int
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&previous); err != nil {
		return false, err
	}
	// Never pool a connection with a modified timeout or an uncertain transaction.
	// A cleanup failure cannot turn a committed event into a retryable one.
	reusable := false
	defer func() {
		if !reusable {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if _, err = conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		return false, err
	}
	restore := fmt.Sprintf("PRAGMA busy_timeout=%d", previous)
	timing.enter("begin")
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		if !stageDatabaseBusy(err) {
			return false, err
		}
		timing.enter("restore")
		if _, reset := conn.ExecContext(ctx, restore); reset != nil {
			return false, reset
		}
		reusable = true
		return true, err
	}
	db.eventLog.beginTx()
	var undo *txUndo
	committed := false
	defer func() {
		if !committed {
			db.eventLog.abortTx(undo)
			_ = tx.Rollback()
		}
	}()
	// Restore inside the acquired transaction so normal statements and
	// commit keep their original busy policy. No retry past this point.
	timing.enter("restore")
	if _, err := tx.ExecContext(ctx, restore); err != nil {
		return false, err
	}
	if err := fn(tx); err != nil {
		return false, err
	}
	undo, err = db.eventLog.flushTx()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	committed = true
	db.eventLog.commitTx(undo)
	reusable = true
	return false, nil
}

// Release the database mutex while waiting. Keep the original session
// ordered and share one deadline across every backoff and reacquisition.
func waitStageWriter(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

package clipboardstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"time"
)

// File publication must not retire its recovery intent after only a
// WAL/NORMAL commit. Pin one pooled connection, use FULL for this transaction
// only, then restore the ordinary clipboard connection policy.
func (s *Store) beginPublicationTx(ctx context.Context) (*sql.Tx, func(), error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	release := func() {
		reset, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := conn.ExecContext(reset, "PRAGMA synchronous = NORMAL"); err != nil {
			slog.Warn("clipboard_publication_sync_policy_restore_failed", "error", err)
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}
	if _, err = conn.ExecContext(ctx, "PRAGMA synchronous = FULL"); err != nil {
		release()
		return nil, nil, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		release()
		return nil, nil, err
	}
	return tx, release, nil
}

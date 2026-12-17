package chatruntime

import (
	"context"
	"database/sql"
)

// HasActiveWork is deliberately independent of the visible, paginated session
// directory. An old session can still own a live turn or a pending follow-up.
func (s *Service) HasActiveWork(ctx context.Context) (bool, error) {
	s.runsMu.RLock()
	busy := len(s.activeRuns) != 0
	s.runsMu.RUnlock()
	if busy {
		return true, nil
	}
	err := s.store.db.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT
    EXISTS (SELECT 1 FROM chat_runtime_sessions WHERE state IN ('starting','running','waiting_input','interrupting')) OR
    EXISTS (SELECT 1 FROM chat_runtime_commands WHERE status NOT IN ('completed','failed','cancelled')) OR
    EXISTS (SELECT 1 FROM chat_runtime_queue WHERE state IN ('queued','leased','running'))`).Scan(&busy)
	})
	return busy, err
}

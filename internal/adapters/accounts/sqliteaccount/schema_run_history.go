package sqliteaccount

import (
	"context"
	"database/sql"
	"fmt"
)

// The index stores only the first surviving association for each Run.
// Its timestamp is read from the authoritative ledger at query time.
// Installed and rebuilt transactionally only when schema capability is absent.
const runHistorySchema = `
CREATE INDEX IF NOT EXISTS idx_usage_agent_run_first ON usage_agent_runs(run_id,usage_id);
CREATE TABLE IF NOT EXISTS usage_run_history (
 run_id TEXT PRIMARY KEY NOT NULL,
 first_usage_id INTEGER NOT NULL UNIQUE
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS usage_run_history_insert AFTER INSERT ON usage_agent_runs
BEGIN
 INSERT INTO usage_run_history(run_id,first_usage_id) VALUES(new.run_id,new.usage_id)
 ON CONFLICT(run_id) DO UPDATE SET first_usage_id=MIN(first_usage_id,excluded.first_usage_id);
END;
CREATE TRIGGER IF NOT EXISTS usage_run_history_delete AFTER DELETE ON usage_agent_runs
WHEN EXISTS(SELECT 1 FROM usage_run_history WHERE run_id=old.run_id AND first_usage_id=old.usage_id)
BEGIN
 DELETE FROM usage_run_history WHERE run_id=old.run_id;
 INSERT INTO usage_run_history(run_id,first_usage_id)
 SELECT run_id,MIN(usage_id) FROM usage_agent_runs WHERE run_id=old.run_id GROUP BY run_id;
END;
CREATE TRIGGER IF NOT EXISTS usage_run_history_update AFTER UPDATE OF usage_id,run_id ON usage_agent_runs
WHEN old.usage_id<>new.usage_id OR old.run_id<>new.run_id
BEGIN
 DELETE FROM usage_run_history WHERE run_id=old.run_id AND first_usage_id=old.usage_id;
 INSERT INTO usage_run_history(run_id,first_usage_id)
 SELECT run_id,MIN(usage_id) FROM usage_agent_runs WHERE run_id=old.run_id GROUP BY run_id
 ON CONFLICT(run_id) DO UPDATE SET first_usage_id=excluded.first_usage_id;
 INSERT INTO usage_run_history(run_id,first_usage_id) VALUES(new.run_id,new.usage_id)
 ON CONFLICT(run_id) DO UPDATE SET first_usage_id=MIN(first_usage_id,excluded.first_usage_id);
END;
`

func ensureRunHistory(ctx context.Context, c *sql.Conn) error {
	var n int
	if err := c.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE
 (type='index' AND name='idx_usage_agent_run_first') OR (type='table' AND name='usage_run_history') OR (type='trigger' AND name IN ('usage_run_history_insert','usage_run_history_delete','usage_run_history_update'))`).Scan(&n); err != nil {
		return err
	}
	if n == 5 {
		return nil
	}
	// Refuse to discard unknown extensions when repairing an existing derived table.
	var exists bool
	if err := c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='usage_run_history')`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		cols, err := readTableColumnSet(ctx, c, "usage_run_history")
		if err != nil {
			return err
		}
		for col := range cols {
			if col != "run_id" && col != "first_usage_id" {
				return fmt.Errorf("%w: unknown run history column=%s", ErrIncompatibleDatabase, col)
			}
		}
	}
	if _, err := c.ExecContext(ctx, runHistorySchema); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, `DELETE FROM usage_run_history;
 INSERT INTO usage_run_history(run_id,first_usage_id)
 SELECT run_id,MIN(usage_id) FROM usage_agent_runs GROUP BY run_id;`); err != nil {
		return err
	}
	return nil
}

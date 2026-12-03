package networkidentity

import (
	"context"
	"database/sql"
)

// Migrate under the exclusive store lease, in one immediate transaction.
// Existing rows and old binaries' inserts default to active. The original
// primary key, digest and payload are untouched; the partial index supports
// active capacity counts without changing permanent replay lookups.
func migrateClipboardOutboxArchive(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(clipboard_outbox)")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var defaultValue sql.NullString
		if err = rows.Scan(&cid, &name, &typ, &notnull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "archived" {
			found = true
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if !found {
		if _, err = tx.ExecContext(ctx, "ALTER TABLE clipboard_outbox ADD COLUMN archived INTEGER NOT NULL DEFAULT 0 CHECK(typeof(archived)='integer' AND archived IN (0,1) AND (archived=0 OR (state IN ('accepted','expired','retired') AND envelope IS NULL AND lease='' AND lease_until=0 AND next_attempt=0)))"); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS clipboard_outbox_active
 ON clipboard_outbox(issuer,seq) WHERE archived=0;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

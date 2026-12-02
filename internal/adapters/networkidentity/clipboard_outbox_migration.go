package networkidentity

import (
	"context"
	"database/sql"
)

// Migrate under the exclusive store lease, in one immediate transaction.
// Older rows receive revision 1. All subsequent updates must increment it.
// The trigger fences older binaries and accidental non-versioned writes.
func migrateClipboardOutboxRevision(ctx context.Context, db *sql.DB) error {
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
		if name == "revision" {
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
		if _, err = tx.ExecContext(ctx, "ALTER TABLE clipboard_outbox ADD COLUMN revision INTEGER NOT NULL DEFAULT 1 CHECK(typeof(revision)='integer' AND revision>=1)"); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS clipboard_outbox_revision_guard BEFORE UPDATE ON clipboard_outbox
 WHEN typeof(NEW.revision)!='integer' OR OLD.revision>=9223372036854775807 OR NEW.revision!=OLD.revision+1
 BEGIN SELECT RAISE(ABORT,'clipboard_outbox_revision_required'); END;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

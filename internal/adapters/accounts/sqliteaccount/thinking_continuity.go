package sqliteaccount

import (
	"context"
	"database/sql"
	"errors"
	"github.com/madou1217/ai_home/application/inferencegateway"
)

const thinkingContinuitySchema = `CREATE TABLE IF NOT EXISTS thinking_continuity (
 history_key BLOB PRIMARY KEY CHECK(length(history_key)=32),
 digest BLOB NOT NULL CHECK(length(digest)=32),
 ciphertext BLOB NOT NULL,
 expires_ms INTEGER NOT NULL,
 poisoned INTEGER NOT NULL DEFAULT 0 CHECK(poisoned IN (0,1))
) WITHOUT ROWID`

func (store *Store) ensureThinkingContinuity(ctx context.Context) error {
	_, err := store.db.ExecContext(ctx, thinkingContinuitySchema)
	return err
}

func (store *Store) ReadThinkingContinuity(ctx context.Context, key [32]byte, now int64) (inferencegateway.ThinkingContinuityRecord, bool, error) {
	var row inferencegateway.ThinkingContinuityRecord
	if err := store.ensureThinkingContinuity(ctx); err != nil {
		return row, false, err
	}
	var digest []byte
	err := store.db.QueryRowContext(ctx, `SELECT digest,ciphertext,expires_ms FROM thinking_continuity WHERE history_key=? AND expires_ms>? AND poisoned=0`, key[:], now).Scan(&digest, &row.Ciphertext, &row.ExpiresMS)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	if len(digest) != 32 || len(row.Ciphertext) > 1024*1024 {
		return row, false, nil
	}
	row.Key = key
	copy(row.Digest[:], digest)
	return row, true, nil
}

func (store *Store) WriteThinkingContinuity(ctx context.Context, row inferencegateway.ThinkingContinuityRecord, now int64) error {
	if err := store.ensureThinkingContinuity(ctx); err != nil {
		return err
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM thinking_continuity WHERE expires_ms<=?`, now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO thinking_continuity(history_key,digest,ciphertext,expires_ms) VALUES(?,?,?,?)
 ON CONFLICT(history_key) DO UPDATE SET poisoned=CASE WHEN digest<>excluded.digest THEN 1 ELSE poisoned END`, row.Key[:], row.Digest[:], row.Ciphertext, row.ExpiresMS); err != nil {
		return err
	}
	// Keep disk usage bounded; retain the just-written row on ties.
	if _, err = tx.ExecContext(ctx, `DELETE FROM thinking_continuity WHERE history_key IN (
 SELECT history_key FROM thinking_continuity WHERE history_key<>? ORDER BY expires_ms DESC, history_key DESC LIMIT -1 OFFSET 2047)`, row.Key[:]); err != nil {
		return err
	}
	var poisoned bool
	if err := tx.QueryRowContext(ctx, `SELECT poisoned FROM thinking_continuity WHERE history_key=?`, row.Key[:]).Scan(&poisoned); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if poisoned {
		return inferencegateway.ErrThinkingContinuityConflict
	}
	return nil
}

func (store *Store) RenewThinkingContinuity(ctx context.Context, keys map[[32]byte][32]byte, now, expiry int64) (bool, error) {
	if len(keys) == 0 {
		return true, nil
	}
	if err := store.ensureThinkingContinuity(ctx); err != nil {
		return false, err
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	for key, digest := range keys {
		res, err := tx.ExecContext(ctx, `UPDATE thinking_continuity SET expires_ms=? WHERE history_key=? AND digest=? AND poisoned=0 AND expires_ms>?`, expiry, key[:], digest[:], now)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return false, err
		}
	}
	return true, tx.Commit()
}

package journal

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// AcknowledgeUncertain is an authority-local operator action, not a transport
// operation. Preserve the original unresolved state/result and fingerprint:
// even after admission is reopened, the old UUID can never execute again.
// The caller must hold the exclusive authority lease and check observation
// against live filesystem evidence immediately before calling this method.
func (j *Journal) AcknowledgeUncertain(ctx context.Context, id, digest, note string) error {
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || u.String() != id {
		return errors.New("invalid operation ID")
	}
	if raw, e := hex.DecodeString(digest); e != nil || len(raw) != 32 || strings.ToLower(digest) != digest {
		return errors.New("invalid observation SHA-256")
	}
	note = strings.TrimSpace(note)
	if len(note) == 0 || len(note) > 1024 || strings.ContainsRune(note, 0) {
		return errors.New("bounded operator note required")
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var prior State
	err = tx.QueryRowContext(ctx, "SELECT state FROM operations WHERE id=?", id).Scan(&prior)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("operation not found")
	}
	if err != nil {
		return err
	}
	if prior != Intent && prior != Ambiguous {
		return errors.New("operation is not uncertain")
	}
	// No INSERT OR REPLACE: one immutable acknowledgement per original UUID.
	if _, err = tx.ExecContext(ctx, "INSERT INTO operation_reconciliation(id,prior_state,observation_sha256,note,acknowledged_ns) VALUES(?,?,?,?,?)", id, prior, digest, note, time.Now().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

package journal

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

const ownedPTYOperation = "workspace.remote_pty.open_owned.v1"

// PTYTerminated checks an exact launch's durable seal. The original
// launch outcome remains immutable for audit, even if launch commit failed.
func (j *Journal) PTYTerminated(ctx context.Context, id string, payload any) (sealed, launched bool, err error) {
	digest, err := fingerprint(ownedPTYOperation, payload)
	if err != nil {
		return false, false, err
	}
	var stored, operation, original string
	var state State
	err = j.db.QueryRowContext(ctx, "SELECT p.fingerprint,o.operation,o.fingerprint,o.state FROM pty_termination p LEFT JOIN operations o ON o.id=p.id WHERE p.id=?", id).Scan(&stored, &operation, &original, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if stored != digest || original != digest || operation != ownedPTYOperation {
		return false, false, ErrIdentityConflict
	}
	return true, state != Rejected, nil
}

// SealOwnedPTY is reserved for a caller serializing against PTY admission.
// For absent launches it inserts a rejected tombstone and seal atomically,
// even if a different launch is unresolved. For existing launches the
// caller MUST have confirmed direct process termination of the exact
// in-memory owned handle. Never infer termination from missing handles.
func (j *Journal) SealOwnedPTY(ctx context.Context, id string, payload any, confirmed bool) error {
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || u.String() != id {
		return ErrInvalidTicket
	}
	digest, err := fingerprint(ownedPTYOperation, payload)
	if err != nil {
		return err
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var operation, stored string
	err = tx.QueryRowContext(ctx, "SELECT operation,fingerprint FROM operations WHERE id=?", id).Scan(&operation, &stored)
	now := time.Now().UnixNano()
	if errors.Is(err, sql.ErrNoRows) {
		if confirmed {
			return ErrInvalidTicket
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO operations(id,operation,fingerprint,state,result,created_ns,updated_ns) VALUES(?,?,?,?,?,?,?)", id, ownedPTYOperation, digest, Rejected, []byte("null"), now, now)
		if err != nil {
			return err
		}
	} else {
		if err != nil {
			return err
		}
		if operation != ownedPTYOperation || stored != digest {
			return ErrIdentityConflict
		}
		var existing string
		err = tx.QueryRowContext(ctx, "SELECT fingerprint FROM pty_termination WHERE id=?", id).Scan(&existing)
		if err == nil {
			if existing != digest {
				return ErrIdentityConflict
			}
			return tx.Commit()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !confirmed {
			return ErrUnresolved
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO pty_termination(id,fingerprint,recorded_ns) VALUES(?,?,?)", id, digest, now); err != nil {
		return err
	}
	return tx.Commit()
}

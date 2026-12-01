package journal

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

const ownedPTYOperation = "workspace.remote_pty.open_owned.v1"

// UnsealedOwnedPTY returns every owned PTY launch without a durable
// termination seal, including committed launches whose in-memory handle was
// lost during a process restart. It is intentionally separate from Pending,
// which only reports intent/ambiguous operations.
func (j *Journal) UnsealedOwnedPTY(ctx context.Context) ([]Outcome, error) {
	const limit = 16
	rows, err := j.db.QueryContext(ctx, `SELECT o.id,o.operation,o.state,o.result,COALESCE(e.evidence,CAST('null' AS BLOB))
		FROM operations o LEFT JOIN operation_evidence e ON e.id=o.id
		WHERE o.operation=? AND NOT EXISTS(SELECT 1 FROM pty_termination p WHERE p.id=o.id AND p.fingerprint=o.fingerprint)
		ORDER BY o.created_ns,o.id LIMIT 17`, ownedPTYOperation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Outcome, 0, 1)
	for rows.Next() {
		var item Outcome
		if err = rows.Scan(&item.ID, &item.Operation, &item.State, &item.Result, &item.Evidence); err != nil {
			return nil, err
		}
		if err = decodeOutcome(&item); err != nil {
			return nil, err
		}
		out = append(out, item)
		if len(out) > limit {
			return nil, errors.New("too many unsealed owned PTY operations")
		}
	}
	return out, rows.Err()
}

// SealOwnedPTYByID is the recovery form used after the guest supervisor has
// independently confirmed termination by immutable PTY UUID. With
// confirmed=false, only Rejected or an Intent whose guest UUID record was
// proven absent may be sealed; the latter is reconciled to Rejected atomically.
// It reuses the original journal fingerprint, so recovery does not need the
// original request payload to remain in memory.
func (j *Journal) SealOwnedPTYByID(ctx context.Context, id string, confirmed bool) error {
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || u.String() != id {
		return ErrInvalidTicket
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var operation, digest string
	var state State
	err = tx.QueryRowContext(ctx, "SELECT operation,fingerprint,state FROM operations WHERE id=?", id).Scan(&operation, &digest, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidTicket
	}
	if err != nil {
		return err
	}
	if operation != ownedPTYOperation {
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
		switch state {
		case Intent:
			// The caller has established that no guest UUID record exists.
			// Reconcile the pre-dispatch intent to Rejected before sealing it.
			if _, err = tx.ExecContext(ctx, "UPDATE operations SET state=?,result=?,updated_ns=? WHERE id=? AND state=?", Rejected, []byte("null"), time.Now().UnixNano(), id, Intent); err != nil {
				return err
			}
		case Rejected:
		default:
			return ErrUnresolved
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO pty_termination(id,fingerprint,recorded_ns) VALUES(?,?,?)", id, digest, time.Now().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

// PTYTerminated checks an exact launch's durable seal. A pre-dispatch intent
// is reconciled to Rejected only when its guest UUID record is absent; a
// dispatched or committed launch retains its original state for audit.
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

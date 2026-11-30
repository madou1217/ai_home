package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

const execLaunchOperation = "workspace.remote_exec.start"
const execCancelled = "launch_cancelled"
const execTerminated = "termination_confirmed"

type ExecSeal struct {
	ID         string
	State      string
	RecordedNS int64
}

// ExecTermination verifies the immutable seal and the original launch
// fingerprint together. A seal is never transferable to another request.
func (j *Journal) ExecTermination(ctx context.Context, id string, payload any) (ExecSeal, bool, error) {
	var seal ExecSeal
	digest, err := fingerprint(execLaunchOperation, payload)
	if err != nil {
		return seal, false, err
	}
	var stored, operation, original string
	var state State
	seal.ID = id
	err = j.db.QueryRowContext(ctx, "SELECT x.fingerprint,x.state,x.recorded_ns,o.operation,o.fingerprint,o.state FROM exec_termination x LEFT JOIN operations o ON o.id=x.id WHERE x.id=?", id).Scan(&stored, &seal.State, &seal.RecordedNS, &operation, &original, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ExecSeal{}, false, nil
	}
	if err != nil {
		return ExecSeal{}, false, err
	}
	if stored != digest || original != digest || operation != execLaunchOperation {
		return ExecSeal{}, false, ErrIdentityConflict
	}
	if seal.RecordedNS <= 0 || (seal.State == execCancelled && state != Rejected) || (seal.State == execTerminated && state != Intent && state != Ambiguous && state != Committed) || (seal.State != execCancelled && seal.State != execTerminated) {
		return ExecSeal{}, false, ErrInvalidTicket
	}
	return seal, true, nil
}

// SealExecTermination is called only by the serialized execution authority.
// For a not-yet-admitted launch, atomically insert a rejected tombstone and
// a seal, without requiring the unrelated unresolved-intent gate to open.
// For an existing launch, the caller must first confirm termination of
// the exact runner-owned job. No missing spool/heartbeat is proof of exit.
// The launch's original result, evidence and fingerprint are never rewritten.
func (j *Journal) SealExecTermination(ctx context.Context, id string, payload any, confirmed bool) (ExecSeal, error) {
	var seal ExecSeal
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || u.String() != id {
		return seal, ErrInvalidTicket
	}
	digest, err := fingerprint(execLaunchOperation, payload)
	if err != nil {
		return seal, err
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return seal, err
	}
	defer tx.Rollback()
	var operation, stored string
	var state State
	err = tx.QueryRowContext(ctx, "SELECT operation,fingerprint,state FROM operations WHERE id=?", id).Scan(&operation, &stored, &state)
	now := time.Now().UnixNano()
	seal = ExecSeal{ID: id, RecordedNS: now}
	if errors.Is(err, sql.ErrNoRows) {
		if confirmed {
			return ExecSeal{}, ErrInvalidTicket
		}
		seal.State = execCancelled
		// Keep the existing rejected-result wire contract for older readers.
		raw, err := json.Marshal(map[string]string{"id": id, "state": execCancelled})
		if err != nil {
			return ExecSeal{}, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO operations(id,operation,fingerprint,state,result,created_ns,updated_ns) VALUES(?,?,?,?,?,?,?)", id, execLaunchOperation, digest, Rejected, raw, now, now); err != nil {
			return ExecSeal{}, err
		}
	} else {
		if err != nil {
			return ExecSeal{}, err
		}
		if operation != execLaunchOperation || stored != digest {
			return ExecSeal{}, ErrIdentityConflict
		}
		var existingFingerprint string
		err = tx.QueryRowContext(ctx, "SELECT fingerprint,state,recorded_ns FROM exec_termination WHERE id=?", id).Scan(&existingFingerprint, &seal.State, &seal.RecordedNS)
		if err == nil {
			if existingFingerprint != digest {
				return ExecSeal{}, ErrIdentityConflict
			}
			if seal.RecordedNS <= 0 || (seal.State == execCancelled && state != Rejected) || (seal.State == execTerminated && state != Intent && state != Ambiguous && state != Committed) || (seal.State != execCancelled && seal.State != execTerminated) {
				return ExecSeal{}, ErrInvalidTicket
			}
			return seal, tx.Commit()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return ExecSeal{}, err
		}
		if !confirmed || state == Rejected {
			return ExecSeal{}, ErrUnresolved
		}
		seal.State = execTerminated
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO exec_termination(id,fingerprint,state,recorded_ns) VALUES(?,?,?,?)", id, digest, seal.State, seal.RecordedNS); err != nil {
		return ExecSeal{}, err
	}
	if err = tx.Commit(); err != nil {
		return ExecSeal{}, err
	}
	return seal, nil
}

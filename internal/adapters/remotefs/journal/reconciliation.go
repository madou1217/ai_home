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

// Reconciliation records the original immutable outcome together with the
// operator's acknowledgement. It is not a success record for the mutation.
type Reconciliation struct {
	OperationID       string `json:"operationId"`
	Operation         string `json:"operation"`
	PriorState        State  `json:"priorState"`
	ObservationSHA256 string `json:"observationSha256"`
	Note              string `json:"note"`
	AcknowledgedNS    int64  `json:"acknowledgedNs"`
}
type ReconciliationPage struct {
	Records   []Reconciliation `json:"records"`
	NextAfter string           `json:"nextAfter,omitempty"`
}

// Reconciliations pages over immutable IDs. No offsets, unbounded read or
// updates to the original mutation. Use from the offline authority operator.
func (j *Journal) Reconciliations(ctx context.Context, after string, limit int) (ReconciliationPage, error) {
	out := ReconciliationPage{Records: make([]Reconciliation, 0)}
	if after != "" {
		u, err := uuid.Parse(after)
		if err != nil || u == uuid.Nil || u.String() != after {
			return out, errors.New("invalid reconciliation cursor")
		}
	}
	if limit < 1 || limit > 256 {
		return out, errors.New("reconciliation limit must be 1..256")
	}
	rows, err := j.db.QueryContext(ctx, `SELECT r.id,o.operation,r.prior_state,r.observation_sha256,r.note,r.acknowledged_ns
      FROM operation_reconciliation r JOIN operations o ON o.id=r.id
      WHERE r.id>? ORDER BY r.id LIMIT ?`, after, limit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Reconciliation
		if err = rows.Scan(&r.OperationID, &r.Operation, &r.PriorState, &r.ObservationSHA256, &r.Note, &r.AcknowledgedNS); err != nil {
			return ReconciliationPage{}, err
		}
		if len(out.Records) == limit {
			out.NextAfter = out.Records[len(out.Records)-1].OperationID
			break
		}
		out.Records = append(out.Records, r)
	}
	if err = rows.Err(); err != nil {
		return ReconciliationPage{}, err
	}
	return out, nil
}

// IsAcknowledged does not infer success; it only reports the immutable
// operator record authorizing the normal write gate to reopen.
func (j *Journal) IsAcknowledged(ctx context.Context, id string) (bool, error) {
	var yes int
	err := j.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM operation_reconciliation WHERE id=?)", id).Scan(&yes)
	return yes != 0, err
}

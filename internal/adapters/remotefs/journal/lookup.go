package journal

import (
	"context"
	"database/sql"
	"errors"
)

// Lookup verifies a retry's exact request fingerprint without admitting a new
// operation. It is used before consuming a one-time command approval.
func (j *Journal) Lookup(ctx context.Context, id, operation string, payload any) (Outcome, bool, error) {
	digest, err := fingerprint(operation, payload)
	if err != nil {
		return Outcome{}, false, err
	}
	out := Outcome{ID: id}
	var stored string
	err = j.db.QueryRowContext(ctx, `SELECT o.operation,o.fingerprint,o.state,o.result,COALESCE(e.evidence,CAST('null' AS BLOB))
		FROM operations o LEFT JOIN operation_evidence e ON e.id=o.id WHERE o.id=?`, id).Scan(&out.Operation, &stored, &out.State, &out.Result, &out.Evidence)
	if errors.Is(err, sql.ErrNoRows) {
		return Outcome{}, false, nil
	}
	if err != nil {
		return Outcome{}, false, err
	}
	if stored != digest || out.Operation != operation {
		return Outcome{}, true, ErrIdentityConflict
	}
	if err = decodeOutcome(&out); err != nil {
		return Outcome{}, true, err
	}
	return out, true, nil
}

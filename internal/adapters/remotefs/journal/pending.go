package journal

import (
	"context"
	"errors"
)

// Pending returns unresolved operations in creation order. Normal admission
// permits only one. A bounded result rejects an unexpected corrupted/imported
// database rather than silently hiding older unresolved operations.
func (j *Journal) Pending(ctx context.Context) ([]Outcome, error) {
	const limit = 16
	rows, err := j.db.QueryContext(ctx, `SELECT o.id,o.operation,o.state,o.result,COALESCE(e.evidence,CAST('null' AS BLOB))
		FROM operations o LEFT JOIN operation_evidence e ON e.id=o.id
		WHERE o.state IN ('intent','ambiguous') AND NOT EXISTS(SELECT 1 FROM operation_reconciliation r WHERE r.id=o.id) AND NOT (o.operation='workspace.remote_pty.open_owned.v1' AND EXISTS(SELECT 1 FROM pty_termination p WHERE p.id=o.id AND p.fingerprint=o.fingerprint)) AND NOT (o.operation='workspace.remote_exec.start' AND EXISTS(SELECT 1 FROM exec_termination x WHERE x.id=o.id AND x.fingerprint=o.fingerprint AND x.state='termination_confirmed')) ORDER BY o.created_ns,o.id LIMIT 17`)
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
			return nil, errors.New("too many unresolved journal operations")
		}
	}
	return out, rows.Err()
}

package journal

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

type NamespacePhaseName string

const (
	PhaseRetainStarted  NamespacePhaseName = "retain_started"
	PhaseRetained       NamespacePhaseName = "retained"
	PhasePublishStarted NamespacePhaseName = "publish_started"
	PhasePublished      NamespacePhaseName = "published"
)

func phaseNumber(p NamespacePhaseName) int {
	switch p {
	case PhaseRetainStarted:
		return 1
	case PhaseRetained:
		return 2
	case PhasePublishStarted:
		return 3
	case PhasePublished:
		return 4
	default:
		return 0
	}
}

type NamespacePhase struct {
	Sequence    int                `json:"sequence"`
	Phase       NamespacePhaseName `json:"phase"`
	Observation json.RawMessage    `json:"observation"`
	RecordedNS  int64              `json:"recordedNs"`
}
type NamespaceAudit struct {
	Outcome Outcome          `json:"outcome"`
	Phases  []NamespacePhase `json:"phases"`
}

// RecordNamespacePhase is append-only, in order, and only accepts the
// currently active rename intent. A stage is evidence, not authorization
// to perform another side effect. Callers must hold the authority lease.
func (j *Journal) RecordNamespacePhase(ctx context.Context, id string, phase NamespacePhaseName, observation any) error {
	u, err := uuid.Parse(id)
	seq := phaseNumber(phase)
	if err != nil || u == uuid.Nil || u.String() != id || seq == 0 {
		return ErrInvalidTicket
	}
	raw, err := json.Marshal(observation)
	if err != nil || len(raw) > maxEvidence || string(raw) == "null" {
		return errors.New("invalid namespace phase observation")
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active, last int
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations o WHERE o.id=? AND o.operation='rename' AND o.state='intent' AND NOT EXISTS(SELECT 1 FROM operation_reconciliation a WHERE a.id=o.id)), COALESCE((SELECT MAX(seq) FROM namespace_phases WHERE id=?),0)`, id, id).Scan(&active, &last)
	if err != nil {
		return err
	}
	if active != 1 || last != seq-1 {
		return ErrInvalidTicket
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO namespace_phases(id,seq,phase,observation,recorded_ns) VALUES(?,?,?,?,?)", id, seq, phase, raw, time.Now().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}
func (j *Journal) NamespacePhases(ctx context.Context, id string) ([]NamespacePhase, error) {
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || u.String() != id {
		return nil, ErrInvalidTicket
	}
	rows, err := j.db.QueryContext(ctx, "SELECT seq,phase,observation,recorded_ns FROM namespace_phases WHERE id=? ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]NamespacePhase, 0, 4)
	for rows.Next() {
		var r NamespacePhase
		if err = rows.Scan(&r.Sequence, &r.Phase, &r.Observation, &r.RecordedNS); err != nil {
			return nil, err
		}
		if r.Sequence != len(out)+1 || phaseNumber(r.Phase) != r.Sequence || len(r.Observation) > maxEvidence || !json.Valid(r.Observation) || r.RecordedNS <= 0 {
			return nil, errors.New("invalid durable namespace phase sequence")
		}
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

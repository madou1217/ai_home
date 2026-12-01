package journal

import (
	"bytes"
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

// FinalizePublishedRename closes an interrupted final journal write, never a
// partially executed rename. Only the offline authority may call this after
// validating the original request, all four phase observations and a fresh
// namespace inspection. The transaction rechecks the exact evidence reviewed
// by that caller and derives the result from the durable published receipt.
func (j *Journal) FinalizePublishedRename(ctx context.Context, id string, evidence json.RawMessage, phases []NamespacePhase) error {
	u, err := uuid.Parse(id)
	if err != nil || u == uuid.Nil || u.String() != id || len(phases) != 4 || len(evidence) > maxEvidence {
		return ErrInvalidTicket
	}
	var contract struct {
		ReplaceMode string `json:"replaceMode"`
	}
	if json.Unmarshal(evidence, &contract) != nil || (contract.ReplaceMode != "retained-staged" && contract.ReplaceMode != "atomic-destination") {
		return ErrInvalidTicket
	}
	for i, phase := range phases {
		if phase.Sequence != i+1 || phaseNumber(phase.Phase) != i+1 || phase.RecordedNS <= 0 ||
			len(phase.Observation) > maxEvidence || !json.Valid(phase.Observation) || bytes.Equal(phase.Observation, []byte("null")) {
			return ErrInvalidTicket
		}
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var storedEvidence, priorResult []byte
	err = tx.QueryRowContext(ctx, `SELECT e.evidence,o.result FROM operations o JOIN operation_evidence e ON e.id=o.id
		WHERE o.id=? AND o.operation='rename' AND o.state='intent'
		AND NOT EXISTS(SELECT 1 FROM operation_reconciliation r WHERE r.id=o.id)`, id).Scan(&storedEvidence, &priorResult)
	if err != nil {
		return errors.Join(ErrInvalidTicket, err)
	}
	if !bytes.Equal(storedEvidence, evidence) || !bytes.Equal(priorResult, []byte("null")) {
		return ErrInvalidTicket
	}
	rows, err := tx.QueryContext(ctx, "SELECT seq,phase,observation,recorded_ns FROM namespace_phases WHERE id=? ORDER BY seq", id)
	if err != nil {
		return err
	}
	matched := 0
	for rows.Next() {
		var actual NamespacePhase
		if err = rows.Scan(&actual.Sequence, &actual.Phase, &actual.Observation, &actual.RecordedNS); err != nil {
			rows.Close()
			return err
		}
		if matched >= len(phases) || actual.Sequence != phases[matched].Sequence || actual.Phase != phases[matched].Phase ||
			actual.RecordedNS != phases[matched].RecordedNS || !bytes.Equal(actual.Observation, phases[matched].Observation) {
			rows.Close()
			return ErrInvalidTicket
		}
		matched++
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if matched != len(phases) {
		return ErrInvalidTicket
	}
	raw, err := json.Marshal(struct {
		ID       string          `json:"id"`
		State    State           `json:"state"`
		Metadata json.RawMessage `json:"metadata"`
	}{id, Committed, phases[3].Observation})
	if err != nil || len(raw) > maxResult {
		return ErrInvalidTicket
	}
	res, err := tx.ExecContext(ctx, "UPDATE operations SET state='committed',result=?,updated_ns=? WHERE id=? AND operation='rename' AND state='intent'", raw, time.Now().UnixNano(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalidTicket
	}
	return tx.Commit()
}

package networkidentity

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const residentQuery = "SELECT fingerprint,revision,state,starts FROM clipboard_resident_approval WHERE id=1"

func readResident(ctx context.Context, q trustQuerier) (wire.ResidentApproval, error) {
	var a wire.ResidentApproval
	var raw []byte
	e := q.QueryRowContext(ctx, residentQuery).Scan(&raw, &a.Revision, &a.State, &a.Starts)
	if errors.Is(e, sql.ErrNoRows) {
		return wire.ResidentApproval{State: "absent"}, nil
	}
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	if len(raw) != 32 || a.Revision <= 0 || a.Starts < 0 || a.Starts > wire.ResidentMaxStarts {
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	switch a.State {
	case "armed":
		if a.Starts != 0 {
			return wire.ResidentApproval{}, wire.ErrResidentApproval
		}
	case "running":
		if a.Starts == 0 {
			return wire.ResidentApproval{}, wire.ErrResidentApproval
		}
	case "blocked", "disarmed":
	default:
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	a.Fingerprint = hex.EncodeToString(raw)
	return a, nil
}

func (s *Store) ClipboardResidentStatus(ctx context.Context) (wire.ResidentApproval, error) {
	release, err := s.acquireRead()
	if err != nil {
		return wire.ResidentApproval{}, err
	}
	defer release()
	return readResident(ctx, s.readers)
}

// Arm/Disarm require the exact last observed revision. They are explicit
// offline operator actions; an active owner cannot re-arm its own run.
func (s *Store) ArmClipboardResident(ctx context.Context, fp [32]byte, expected int64) (wire.ResidentApproval, error) {
	return s.changeResident(ctx, fp, expected, true)
}
func (s *Store) DisarmClipboardResident(ctx context.Context, expected int64) (wire.ResidentApproval, error) {
	return s.changeResident(ctx, [32]byte{}, expected, false)
}
func (s *Store) changeResident(ctx context.Context, fp [32]byte, expected int64, arm bool) (wire.ResidentApproval, error) {
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	if s.residentActive != 0 || expected < 0 || arm && fp == ([32]byte{}) {
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	tx, e := s.db.BeginTx(ctx)
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	defer tx.Rollback()
	a, e := readResident(ctx, tx)
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	if a.Revision != expected || a.Revision == math.MaxInt64 || !arm && a.State == "absent" {
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	if arm {
		a.Fingerprint = hex.EncodeToString(fp[:])
		a.State = "armed"
	} else {
		a.State = "disarmed"
	}
	a.Starts = 0
	a.Revision++
	raw, e := hex.DecodeString(a.Fingerprint)
	if e != nil {
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO clipboard_resident_approval(id,fingerprint,revision,state,starts) VALUES(1,?,?,?,?) ON CONFLICT(id) DO UPDATE SET fingerprint=excluded.fingerprint,revision=excluded.revision,state=excluded.state,starts=excluded.starts", raw, a.Revision, a.State, a.Starts)
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	if e = tx.Commit(); e != nil {
		return wire.ResidentApproval{}, e
	}
	return a, nil
}

// Begin commits a start before any listener or worker is launched. The
// exclusive store lease distinguishes a prior process crash from a live
// owner; the in-memory guard also rejects a second start in this Store.
func (s *Store) BeginClipboardResident(ctx context.Context, fp [32]byte) (wire.ResidentApproval, error) {
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	if s.residentActive != 0 || fp == ([32]byte{}) {
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	tx, e := s.db.BeginTx(ctx)
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	defer tx.Rollback()
	a, e := readResident(ctx, tx)
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	if a.Fingerprint != hex.EncodeToString(fp[:]) || (a.State != "armed" && a.State != "running") || a.Starts >= wire.ResidentMaxStarts || a.Revision >= math.MaxInt64-1 {
		return wire.ResidentApproval{}, wire.ErrResidentApproval
	}
	a.Revision++
	a.Starts++
	a.State = "running"
	_, e = tx.ExecContext(ctx, "UPDATE clipboard_resident_approval SET revision=?,state=?,starts=? WHERE id=1", a.Revision, a.State, a.Starts)
	if e != nil {
		return wire.ResidentApproval{}, e
	}
	if e = tx.Commit(); e != nil {
		return wire.ResidentApproval{}, e
	}
	s.residentActive = a.Revision
	return a, nil
}

// Finish is called only after all owned workers/listeners join. A clean
// requested stop resets crash attempts; any returned failure latches
// blocked. Abrupt process death leaves running and consumes a start.
func (s *Store) FinishClipboardResident(ctx context.Context, claim wire.ResidentApproval, clean bool) error {
	s.residentMu.Lock()
	defer s.residentMu.Unlock()
	if claim.Revision <= 0 || s.residentActive != claim.Revision {
		return wire.ErrResidentApproval
	}
	tx, e := s.db.BeginTx(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	a, e := readResident(ctx, tx)
	if e != nil {
		return e
	}
	if a != claim || a.State != "running" || a.Revision == math.MaxInt64 {
		return wire.ErrResidentApproval
	}
	a.Revision++
	if clean {
		a.State = "armed"
		a.Starts = 0
	} else {
		a.State = "blocked"
	}
	_, e = tx.ExecContext(ctx, "UPDATE clipboard_resident_approval SET revision=?,state=?,starts=? WHERE id=1", a.Revision, a.State, a.Starts)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	s.residentActive = 0
	return nil
}

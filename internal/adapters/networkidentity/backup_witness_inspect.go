package networkidentity

import (
	"context"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// InspectBackupRecovery compares the current exact offline image with an
// existing running witness under both owner leases. It never transitions
// the witness, opens the protected databases, or grants startup approval.
// required must come from separately retained configuration, not the
// candidate installation's policy or a caller-discovered witness path.
func InspectBackupRecovery(ctx context.Context, root, required string) (result wire.BackupRecoveryInspection, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupRecoveryInspection{}
			// Underlying SQLite errors may contain rejected column values.
			// Never expose candidate/witness contents through error text.
			switch {
			case errors.Is(err, context.Canceled):
				err = context.Canceled
			case errors.Is(err, context.DeadlineExceeded):
				err = context.DeadlineExceeded
			default:
				err = wire.ErrBackupWitness
			}
		}
	}()
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil {
		return result, e
	}
	_, canonical, e := witnessLocations(root, required)
	if e != nil || path == "" || canonical != path {
		return result, wire.ErrBackupWitness
	}
	w, e := openWitness(ctx, root, path, false)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.State != "running" {
		return result, wire.ErrBackupWitness
	}
	snap, e := checkpointWithLease(ctx, root, info, lease)
	if e != nil {
		return result, e
	}
	current, e := readWitnessPolicy(root)
	if e != nil || current != path {
		return result, wire.ErrBackupWitness
	}
	if e = w.validate(); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	return wire.BackupRecoveryInspection{
		Revision: w.record.Revision, State: w.record.State,
		MatchesLastAdmitted: snap.Digest == w.record.Digest,
		FreshnessProven:     false, StartupBlocked: true,
	}, nil
}

package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// The marker lives in the same independent SQLite transaction as the
// running transition. Older binaries create no marker. A marker is bound
// to exactly one witness revision and cannot authorize another session.
const admissionSchema = `CREATE TABLE IF NOT EXISTS witness_admission (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>0),
 digest TEXT NOT NULL
 )`

func (w *witnessOwner) prepareAdmissionTx(ctx context.Context, tx *sql.Tx, digest string) error {
	if w.record.State != "clean" || digest != w.record.Digest {
		return wire.ErrBackupWitness
	}
	if _, e := tx.ExecContext(ctx, admissionSchema); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, "INSERT INTO witness_admission(id,binding,revision,digest) VALUES(1,?,?,?)", w.binding, w.record.Revision+1, digest)
	return e
}

func (w *witnessOwner) consumeAdmissionTx(ctx context.Context, tx *sql.Tx) error {
	if w.record.State != "running" {
		return wire.ErrBackupWitness
	}
	r, e := tx.ExecContext(ctx, `DELETE FROM witness_admission WHERE id=1 AND binding=? AND revision=? AND digest=?
 AND EXISTS(SELECT 1 FROM witness WHERE id=1 AND binding=? AND revision=? AND state='running' AND digest=?)`,
		w.binding, w.record.Revision, w.record.Digest, w.binding, w.record.Revision, w.record.Digest)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return wire.ErrBackupWitness
	}
	return nil
}

func (w *witnessOwner) consumeAdmission(ctx context.Context) error {
	if e := w.validate(); e != nil {
		return e
	}
	tx, e := w.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = w.consumeAdmissionTx(ctx, tx); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	return w.validate()
}

// No protected SQLite handle may be opened before the marker has been
// durably consumed. Interruption after consumption cannot be recovered
// by the pre-write recovery command, even if the old digest matches.
func beginGuardedOpen(ctx context.Context, root string, info os.FileInfo, lease *os.File, required *string) (*witnessOwner, error) {
	w, e := prepareGuardedOpen(ctx, root, info, lease, required)
	if e != nil || w == nil {
		return w, e
	}
	if e = w.consumeAdmission(ctx); e != nil {
		return nil, errors.Join(e, w.close())
	}
	return w, nil
}

// RecoverInterruptedAdmission only cancels a durably recorded, unconsumed
// pre-write admission with no SQLite sidecars. An interrupted witness
// transaction may leave a journal; this deliberately stays blocked rather
// than automatically replaying or removing any witness journal.
// It never blesses a running business session, old
// unmarked record or different digest, and does not open the protected DB.
func RecoverInterruptedAdmission(ctx context.Context, root, required string, revision int64) (result wire.BackupAdmissionRecovery, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupAdmissionRecovery{}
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
	if e := ctx.Err(); e != nil {
		return result, e
	}
	if revision <= 1 {
		return result, wire.ErrBackupWitness
	}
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
	if w.record.State != "running" || w.record.Revision != revision {
		return result, wire.ErrBackupWitness
	}
	if e := rejectOfflineRecoveryMarkers(ctx, w.db); e != nil {
		return result, e
	}
	snap, e := checkpointWithLease(ctx, root, info, lease)
	if e != nil {
		return result, e
	}
	if snap.Digest != w.record.Digest {
		return result, wire.ErrBackupWitness
	}
	current, e := readWitnessPolicy(root)
	if e != nil || current != path {
		return result, wire.ErrBackupWitness
	}
	if e = w.transition(ctx, "clean", snap.Digest, true); e != nil {
		return result, e
	}
	return wire.BackupAdmissionRecovery{Revision: w.record.Revision, State: w.record.State}, nil
}

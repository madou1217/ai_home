package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// A runtime checkpoint attests to one quiescent image within a running
// revision. The witness row keeps the original admission digest until clean.
const runtimeCheckpointSchema = `CREATE TABLE IF NOT EXISTS witness_runtime (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 admitted_digest TEXT NOT NULL,
 checkpoint_digest TEXT NOT NULL
 )`

const runningWitness = `SELECT 1 FROM witness WHERE id=1 AND binding=? AND revision=? AND state='running' AND digest=?`

func (w *witnessOwner) runtimeTx(ctx context.Context, change func(*sql.Tx, []any) error) error {
	if w.record.State != "running" || w.record.Revision <= 1 {
		return wire.ErrBackupWitness
	}
	if err := w.validate(); err != nil {
		return err
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyDurableSQLite(ctx, tx); err != nil {
		return err
	}
	// BEGIN IMMEDIATE keeps this check and the marker change in the same
	// writer transaction, including when the marker is already absent.
	binding := []any{w.binding, w.record.Revision, w.record.Digest}
	var found int
	if err = tx.QueryRowContext(ctx, runningWitness, binding...).Scan(&found); err != nil {
		return err
	}
	if err = change(tx, binding); err != nil {
		return err
	}
	if err = tx.Commit(); errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
		return ctx.Err()
	}
	// No fallible validation/cleanup follows a known successful commit.
	// Callers distinguish a commit error (unknown outcome) from errors after
	// this function has returned nil and published their clean state.
	return err
}

// A runtime or admission recovery must not consume its marker while a
// separate offline transition exists, even if a corrupt witness contains
// both markers. Check before any write and again in the same transaction.
func rejectOfflineRecoveryMarkers(ctx context.Context, q schemaFenceQueryer) error {
	var n int
	if e := q.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_schema WHERE lower(name) IN ('witness_identity_compaction','witness_disposition_migration','witness_exchange_migration','witness_outbox_migration','witness_history_rollover','witness_segment_authority_transition','witness_segment_compaction','witness_segment_repack_prior')`).Scan(&n); e != nil || n != 0 {
		return wire.ErrBackupWitness
	}
	if e := q.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_schema WHERE lower(name)='witness_receipt_binding'`).Scan(&n); e != nil {
		return e
	}
	if n != 0 {
		if e := q.QueryRowContext(ctx, "SELECT count(*) FROM main.witness_receipt_binding").Scan(&n); e != nil || n != 0 {
			return wire.ErrBackupWitness
		}
	}
	return nil
}

func (w *witnessOwner) clearRuntimeCheckpoint(ctx context.Context, latest string) error {
	return w.runtimeTx(ctx, func(tx *sql.Tx, binding []any) error {
		if latest == "" {
			if _, err := tx.ExecContext(ctx, runtimeCheckpointSchema); err != nil {
				return err
			}
			// No new marker is possible before activation. Clear old revisions
			// only, and check that this revision has no unexpected marker.
			if _, err := tx.ExecContext(ctx, "DELETE FROM witness_runtime WHERE id=1 AND revision<?", w.record.Revision); err != nil {
				return err
			}
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM witness_runtime").Scan(&n); err != nil || n != 0 {
				return wire.ErrBackupWitness
			}
			return nil
		}
		return deleteRuntimeCheckpoint(ctx, tx, append(binding, latest))
	})
}

func (w *witnessOwner) publishRuntimeCheckpoint(ctx context.Context, digest string) error {
	return w.runtimeTx(ctx, func(tx *sql.Tx, binding []any) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO witness_runtime(id,binding,revision,admitted_digest,checkpoint_digest) VALUES(1,?,?,?,?)`, append(binding, digest)...)
		return err
	})
}

func (w *witnessOwner) consumeRuntimeCheckpoint(ctx context.Context, digest string) error {
	if w.record.Revision == 1<<63-1 || !wire.ValidBackupDigest(digest) {
		return wire.ErrBackupWitness
	}
	err := w.runtimeTx(ctx, func(tx *sql.Tx, binding []any) error {
		if e := rejectOfflineRecoveryMarkers(ctx, tx); e != nil {
			return e
		}
		if err := deleteRuntimeCheckpoint(ctx, tx, append(binding, digest)); err != nil {
			return err
		}
		return w.updateRecordTx(ctx, tx, "clean", digest)
	})
	if err == nil {
		w.record = wire.BackupWitnessStatus{Revision: w.record.Revision + 1, State: "clean", Digest: digest}
	}
	return err
}

func deleteRuntimeCheckpoint(ctx context.Context, tx *sql.Tx, binding []any) error {
	r, err := tx.ExecContext(ctx, `DELETE FROM witness_runtime WHERE id=1 AND binding=? AND revision=? AND admitted_digest=? AND checkpoint_digest=?`, binding...)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return wire.ErrBackupWitness
	}
	return nil
}

func (w *witnessOwner) validatePolicy(root string) error {
	path, err := readWitnessPolicy(root)
	if err != nil || path != w.path {
		return wire.ErrBackupWitness
	}
	return nil
}

func (w *witnessOwner) finishRuntime(root string, lease *os.File, latest string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	snap, err := checkpointWithLease(ctx, root, w.rootInfo, lease)
	if err != nil || snap.Digest != latest || w.validatePolicy(root) != nil || w.consumeRuntimeCheckpoint(ctx, latest) != nil {
		return wire.ErrBackupWitnessRunning
	}
	return nil
}

// RecoverInterruptedRuntime requires the expected running revision and an
// independently retained witness location. Both leases are held through the
// exact-image check and the single-use clean transition. No protected SQLite
// connection is opened, and any journal blocks recovery.
func RecoverInterruptedRuntime(ctx context.Context, root, required string, revision int64) (result wire.BackupRuntimeRecovery, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupRuntimeRecovery{}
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
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if revision <= 1 || revision == 1<<63-1 {
		return result, wire.ErrBackupWitness
	}
	info, lease, err := existingBackupLease(root)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	_, path, err := witnessLocations(root, required)
	if err != nil {
		return result, err
	}
	policy, err := readWitnessPolicy(root)
	if err != nil || path != policy {
		return result, wire.ErrBackupWitness
	}
	w, err := openWitness(ctx, root, path, false)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.State != "running" || w.record.Revision != revision {
		return result, wire.ErrBackupWitness
	}
	if e := rejectOfflineRecoveryMarkers(ctx, w.db); e != nil {
		return result, e
	}
	snap, err := checkpointWithLease(ctx, root, info, lease)
	if err != nil {
		return result, err
	}
	if err = w.validatePolicy(root); err != nil {
		return result, err
	}
	if err = w.consumeRuntimeCheckpoint(ctx, snap.Digest); err != nil {
		return result, err
	}
	return wire.BackupRuntimeRecovery{Revision: w.record.Revision, State: w.record.State}, nil
}

// Keep this descriptor alive until all identity SQLite connections have
// closed. On POSIX, closing a separately opened descriptor for the database
// inode could release SQLite's process-wide byte-range locks.
func openRuntimeIdentityImage(path string) (result *os.File, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if result == nil {
			err = errors.Join(err, f.Close())
		}
	}()
	if err = backupPrivateHandle(f, false); err != nil {
		return nil, err
	}
	var versions [2]byte
	// SQLite header bytes 18 and 19 are the write/read format versions.
	// Check before opening SQLite so a persisted WAL database stays untouched.
	if _, err = f.ReadAt(versions[:], 18); err != nil || versions != [2]byte{1, 1} {
		return nil, wire.ErrBackupWitness
	}
	return f, nil
}

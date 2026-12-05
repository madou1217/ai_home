package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const bindingTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_receipt_binding (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`

// Unlike ordinary admission this operation has TWO independently
// precomputed exact images and no general-purpose admission/runtime
// marker. Old recovery commands cannot consume this marker.
func (w *witnessOwner) beginReceiptBinding(ctx context.Context, after string, migrate bool) error {
	if w.record.State != "clean" || w.record.Revision >= 1<<63-2 || !wire.ValidBackupDigest(after) || after == w.record.Digest {
		return ErrReceiptIndexRequired
	}
	if e := w.validate(); e != nil {
		return e
	}
	tx, e := w.db.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = verifyDurableSQLite(ctx, tx); e != nil {
		return e
	}
	present, e := receiptPublicationFenced(ctx, tx)
	if e != nil {
		return e
	}
	if present {
		return ErrReceiptIndexRequired
	}
	if migrate {
		if _, e = tx.ExecContext(ctx, receiptPublicationFenceDDL); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, bindingTransitionSchema); e != nil {
		return e
	}
	if e = w.updateRecordTx(ctx, tx, "running", w.record.Digest); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO witness_receipt_binding(id,binding,revision,before_digest,after_digest) VALUES(1,?,?,?,?)", w.binding, w.record.Revision+1, w.record.Digest, after); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	w.record.State = "running"
	w.record.Revision++
	return w.validate()
}

func readBindingTransition(ctx context.Context, w *witnessOwner) (after string, err error) {
	var count int
	if e := w.db.QueryRowContext(ctx, "SELECT count(*) FROM main.witness_receipt_binding").Scan(&count); e != nil || count != 1 {
		return "", ErrReceiptIndexRequired
	}
	e := w.db.QueryRowContext(ctx, `SELECT CASE WHEN typeof(after_digest)='text' AND octet_length(after_digest)=64 THEN after_digest ELSE '' END
 FROM main.witness_receipt_binding WHERE typeof(id)='integer' AND id=1 AND typeof(binding)='text' AND binding=?
 AND typeof(revision)='integer' AND revision=? AND typeof(before_digest)='text' AND before_digest=?`, w.binding, w.record.Revision, w.record.Digest).Scan(&after)
	if e != nil || !wire.ValidBackupDigest(after) || after == w.record.Digest {
		return "", ErrReceiptIndexRequired
	}
	return after, nil
}

func (w *witnessOwner) finishReceiptBinding(ctx context.Context, digest, after string, migrated bool) error {
	if w.record.Revision == 1<<63-1 || !wire.ValidBackupDigest(after) || (digest != w.record.Digest && digest != after) {
		return ErrReceiptIndexRequired
	}
	e := w.runtimeTx(context.WithoutCancel(ctx), func(tx *sql.Tx, args []any) error {
		present, e := receiptPublicationFenced(ctx, tx)
		if e != nil {
			return e
		}
		if migrated && !present {
			return ErrReceiptIndexRequired
		}
		if present && !migrated {
			// Only an exact preimage recovery of a migration may remove
			// the temporary publication barrier. Never remove after commit.
			if digest != w.record.Digest {
				return ErrReceiptIndexRequired
			}
			if _, e = tx.ExecContext(ctx, "DROP TRIGGER main.receipt_migration_catalog_fence"); e != nil {
				return e
			}
		}
		r, e := tx.ExecContext(ctx, `DELETE FROM main.witness_receipt_binding WHERE id=1 AND binding=? AND revision=? AND before_digest=? AND after_digest=?`, append(args, after)...)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return ErrReceiptIndexRequired
		}
		return w.updateRecordTx(ctx, tx, "clean", digest)
	})
	if e == nil {
		w.record = wire.BackupWitnessStatus{Revision: w.record.Revision + 1, State: "clean", Digest: digest}
	}
	return e
}

// Explicitly resolve a sidecar-free exact preimage or predicted postimage.
// No source writes, journal replay, archive replacement or fresh digest
// approval. A crash during an actual SQLite transaction with a journal
// remains blocked, as does any image differing from the two commitments.
func RecoverReceiptBinding(ctx context.Context, root, required string, revision int64) (result wire.IdentitySchemaFenceStatus, err error) {
	defer func() {
		if err != nil {
			result = wire.IdentitySchemaFenceStatus{}
		}
	}()
	if revision <= 1 || revision == 1<<63-1 || !filepath.IsAbs(required) {
		return result, ErrReceiptIndexRequired
	}
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil || path != required {
		return result, ErrReceiptIndexRequired
	}
	w, e := openFenceWitnessState(ctx, root, path, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.State != "running" || w.record.Revision != revision {
		return result, ErrReceiptIndexRequired
	}
	after, e := readBindingTransition(ctx, w.witnessOwner)
	if e != nil {
		return result, e
	}
	source, e := openFenceImage(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	snap, e := checkpointWithImages(ctx, root, info, lease, source, nil)
	if e != nil || (snap.Digest != w.record.Digest && snap.Digest != after) {
		return result, ErrReceiptIndexRequired
	}
	f, _, e := inspectFenceImage(ctx, source)
	if e != nil || !f {
		return result, ErrReceiptIndexRequired
	}
	b, e := bindingFromImage(ctx, source)
	// The independently precommitted pair can now also be a v4->v4
	// rotation. A valid preimage may be v2/v3/v4; a postimage must be
	// bound. Exact full-image commitments, not a caller-provided digest,
	// authorize recovery. Unknown bytes and sidecars still fail closed.
	if e != nil || (snap.Digest == after && b == nil) {
		return result, ErrReceiptIndexRequired
	}
	checked, e := checkpointWithImages(ctx, root, info, lease, source, nil)
	if e != nil || checked != snap {
		return result, ErrReceiptIndexRequired
	}
	pages, e := fencePageBudget(ctx, w.db, schemaFenceWitnessLimit, 0)
	if e != nil {
		return result, e
	}
	if e = checkFenceDirectoryWritable(w.path); e != nil {
		return result, e
	}
	if e = w.promote(ctx, pages); e != nil {
		return result, e
	}
	checked, e = checkpointWithImages(ctx, root, info, lease, source, nil)
	if e != nil || checked != snap {
		return result, ErrReceiptIndexRequired
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	if e = w.finishReceiptBinding(ctx, snap.Digest, after, b != nil && b.MigratedReceipts); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	version := 2
	if b != nil {
		version = 3
		if b.FullHistory {
			version = 4
		}
		if b.MigratedReceipts {
			version = 5
		}
		if b.MigratedDispositions {
			version = 6
		}
		if b.MigratedExchanges {
			version = 7
		}
		if b.MigratedOutbox {
			version = 8
		}
		if b.RolledHistory {
			version = 9
		}
	}
	return wire.IdentitySchemaFenceStatus{Version: version, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: w.record.Digest, ReceiptIndexBinding: b}, nil
}

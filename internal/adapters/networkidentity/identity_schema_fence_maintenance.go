package networkidentity

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	"modernc.org/sqlite/vfs"
)

var ErrIdentitySchemaFenceUncertain = errors.New("network_identity_schema_fence_outcome_uncertain: inspect witness and schema-fence-status; never downgrade or retry blindly")

// Same private installation and independent witness leases as ordinary
// startup. No creation, admission, or schema change in this wrapper.
func withSchemaFenceWitness(ctx context.Context, root, required string, work func(os.FileInfo, *os.File, *fenceWitness) error) (err error) {
	if !filepath.IsAbs(required) {
		return ErrIdentitySchemaFence
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil {
		return e
	}
	_, canonical, e := witnessLocations(root, required)
	if e != nil || path == "" || canonical != path || required != canonical {
		return ErrIdentitySchemaFence
	}
	w, e := openFenceWitness(ctx, root, path)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.State != "clean" {
		return wire.ErrBackupWitnessRunning
	}
	if e = work(info, lease, w); e != nil {
		return e
	}
	if e = w.validatePolicy(root); e != nil {
		return e
	}
	if w.closeVFS != nil {
		sum, e := w.fingerprint(ctx)
		if e != nil || sum != w.original {
			return ErrIdentitySchemaFence
		}
	}
	return w.validate()
}

func openFenceImage(root string) (*os.File, error) {
	path := filepath.Join(root, "identity.db")
	info, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	f, e := openPrivateMetadataRead(path, info)
	if e != nil {
		return nil, e
	}
	var versions [2]byte
	if _, e = f.ReadAt(versions[:], 18); e != nil || versions != [2]byte{1, 1} {
		return nil, errors.Join(ErrIdentitySchemaFence, f.Close())
	}
	return f, nil
}

// Check actual write access without opening a writable SQLite handle.
// Keep the validated descriptor pinned until the SQL writer closes.
// Do not truncate or create a missing database.
func openFenceWritable(path string, expected os.FileInfo) (result *os.File, err error) {
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		return nil, e
	}
	defer func() {
		if result == nil {
			err = errors.Join(err, f.Close())
		}
	}()
	if e = validateBackupHandle(backupFile{path, expected}, f); e != nil {
		return nil, e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return nil, e
	}
	return f, nil
}

// SQLite DELETE journaling also needs write access to its parent. Probe
// with a unique private empty file, never a protected file or sidecar.
func checkFenceDirectoryWritable(dir string) (err error) {
	var token [16]byte
	if _, e := rand.Read(token[:]); e != nil {
		return e
	}
	path := filepath.Join(dir, ".schema-fence-probe-"+hex.EncodeToString(token[:]))
	f, e := createPrivateArchiveFile(path)
	if e != nil {
		return e
	}
	closeErr := f.Close()
	removeErr := os.Remove(path)
	if e = errors.Join(closeErr, removeErr); e != nil {
		return e
	}
	return syncWitnessDirectory(dir)
}

// Only the pinned, already fingerprinted image is exposed through a
// read-only VFS. No pathname reopen or SQLite sidecar access.
func inspectFenceImage(ctx context.Context, source *os.File) (fenced bool, proof fenceIdentityProof, err error) {
	info, e := source.Stat()
	if e != nil {
		return false, proof, e
	}
	if info.Size() < 100 || info.Size() > backupMaxFileBytes {
		return false, proof, ErrIdentitySchemaFence
	}
	name, owner, e := vfs.New(archivePinnedFS{file: source, size: info.Size()})
	if e != nil {
		return false, proof, e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return false, proof, e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	if e = requireFenceIntegrity(ctx, db); e != nil {
		return false, proof, e
	}
	return verifyFenceTarget(ctx, db)
}

// Dedicated offline migration. Never execute ordinary startup schema,
// unrelated migrations, or create missing identities. The exact approved
// checkpoint and supported schema are verified BEFORE witness admission.
func EnableIdentitySchemaFence(ctx context.Context, root, required, expected string) (wire.IdentitySchemaFenceStatus, error) {
	return enableIdentitySchemaFence(ctx, root, required, expected, nil, false, false, "")
}
func enableIdentitySchemaFence(ctx context.Context, root, required, expected string, cfg *ReceiptIndexConfig, full, rotate bool, replica string) (result wire.IdentitySchemaFenceStatus, err error) {
	if !wire.ValidBackupDigest(expected) {
		return result, ErrIdentitySchemaFence
	}
	started := false
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		if expected != w.record.Digest {
			return ErrIdentitySchemaFence
		}
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() {
			if source != nil {
				e = errors.Join(e, source.Close())
			}
		}()
		before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before.Digest != expected {
			return ErrIdentitySchemaFence
		}
		fenced, proof, e := inspectFenceImage(ctx, source)
		if e != nil {
			return e
		}
		binding, e := bindingFromImage(ctx, source)
		if e != nil {
			return e
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, binding); e != nil {
			return e
		}
		if binding != nil && binding.SegmentedHistory {
			return ErrHistorySegments
		}
		migrate := replica != ""
		if binding != nil && binding.MigratedReceipts && (rotate || migrate) {
			return ErrReceiptIndexRequired
		}
		if migrate && (binding == nil || !binding.FullHistory) {
			return ErrReceiptIndexRequired
		}
		var target *wire.ReceiptIndexBinding
		if cfg != nil {
			if !fenced {
				return ErrReceiptIndexRequired
			}
			if rotate {
				if binding == nil || cfg.Revision <= binding.Revision {
					return ErrReceiptIndexRequired
				}
				// Validate the old binding first. v3 allows later local
				// archived members (except receipts); v4 requires equality.
				// The new archive is then checked for complete coverage
				// against precisely the same pinned source. Transitivity
				// proves every old member remains present, without keeping
				// two full archive maps alive simultaneously.
				if e = verifyRotationPreimage(ctx, root, w.witnessOwner, source, *binding); e != nil {
					return e
				}
			}
			idx, e := loadReceiptIndex(ctx, root, w.witnessOwner, *cfg)
			if e != nil {
				return errors.Join(ErrReceiptIndex, e)
			}
			if full && binding == nil {
				return ErrReceiptIndexRequired
			}
			if e = idx.reconcilePolicy(ctx, source, full); e != nil {
				return e
			}
			if !rotate && !matchesReceiptBinding(binding, cfg, idx) {
				return ErrReceiptIndexRequired
			}
			target = &wire.ReceiptIndexBinding{Directory: cfg.Directory, Revision: cfg.Revision, Digest: idx.digest, FullHistory: full || (binding != nil && binding.FullHistory), MigratedReceipts: migrate || (binding != nil && binding.MigratedReceipts), MigratedDispositions: binding != nil && binding.MigratedDispositions, MigratedExchanges: binding != nil && binding.MigratedExchanges, MigratedOutbox: binding != nil && binding.MigratedOutbox, RolledHistory: binding != nil && binding.RolledHistory}
			if migrate {
				if e = verifyMigrationReplica(ctx, root, w.witnessOwner, *binding, replica); e != nil {
					return e
				}
			}
		}
		checked, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || checked != before {
			return ErrIdentitySchemaFence
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = w.validate(); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if fenced && !rotate && !migrate && (cfg == nil || (binding != nil && (!full || binding.FullHistory))) {
			version := 2
			if binding != nil {
				version = 3
				if binding.FullHistory {
					version = 4
				}
				if binding.MigratedReceipts {
					version = 5
				}
				if binding.MigratedDispositions {
					version = 6
				}
				if binding.MigratedExchanges {
					version = 7
				}
				if binding.MigratedOutbox {
					version = 8
				}
				if binding.RolledHistory {
					version = 9
				}
			}
			result = wire.IdentitySchemaFenceStatus{Version: version, Fenced: true, Revision: w.record.Revision, CheckpointDigest: before.Digest, ReceiptIndexBinding: binding}
			return nil
		}
		// Fence consumes running+clean revisions. Leave enough room for
		// at least one subsequent ordinary running+clean startup cycle.
		// transition refuses a new running state at MaxInt64-2 or above.
		if w.record.Revision > math.MaxInt64-5 {
			return ErrIdentitySchemaFence
		}
		// Valid source images near the existing backup cap must fail before
		// any admission. Reserve witness space too: admission/runtime rows
		// and their schema must remain within the existing 1 MiB open limit.
		if before.IdentityBytes > backupMaxFileBytes-schemaFenceGrowthReserve {
			return ErrIdentitySchemaFence
		}
		if e = requireFenceIntegrity(ctx, w.db); e != nil {
			return e
		}
		if e = verifyFenceWitnessSchema(ctx, w.witnessOwner); e != nil {
			return e
		}
		witnessPages, e := fencePageBudget(ctx, w.db, schemaFenceWitnessLimit, 512<<10)
		if e != nil {
			return e
		}

		if e = ctx.Err(); e != nil {
			return e
		}
		// Reject known write-access failures before admission. An already
		// fenced image took the read-only return above. Both protected
		// databases remain untouched by these probes.
		sourceInfo, e := source.Stat()
		if e != nil {
			return e
		}
		writable, e := openFenceWritable(filepath.Join(root, "identity.db"), sourceInfo)
		if e != nil {
			return e
		}
		if e = source.Close(); e != nil {
			_ = writable.Close()
			source = nil
			return e
		}
		source = writable
		if e = checkFenceDirectoryWritable(root); e != nil {
			return e
		}
		if e = checkFenceDirectoryWritable(w.path); e != nil {
			return e
		}
		checked, e = checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || checked != before {
			return ErrIdentitySchemaFence
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = w.validate(); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if e = w.promote(ctx, witnessPages); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		var predicted wire.BackupCheckpoint
		if target != nil {
			predicted, e = predictReceiptBinding(ctx, root, source, before, proof, *target)
			if e != nil {
				return e
			}
			checked, e = checkpointWithImages(ctx, root, info, lease, source, nil)
			if e != nil || checked != before {
				return ErrReceiptIndexRequired
			}
			if e = w.validatePolicy(root); e != nil {
				return e
			}
			if e = w.validate(); e != nil {
				return e
			}
			if e = ctx.Err(); e != nil {
				return e
			}
		}
		// From the first attempted witness transition, errors are uncertain.
		// No protected write until admission is durably consumed.
		started = true
		if target != nil {
			if e = w.beginReceiptBinding(ctx, predicted.Digest, migrate); e != nil {
				return e
			}
			if e = syncWitnessDirectory(w.path); e != nil {
				return e
			}
		} else {
			if e = w.transition(context.WithoutCancel(ctx), "running", expected, false); e != nil {
				return e
			}
			if e = syncWitnessDirectory(w.path); e != nil {
				return e
			}
			if e = ctx.Err(); e != nil {
				return e
			}
			if e = w.consumeAdmission(context.WithoutCancel(ctx)); e != nil {
				return e
			}
			if e = syncWitnessDirectory(w.path); e != nil {
				return e
			}
			if e = ctx.Err(); e != nil {
				return e
			}
			if e = w.clearRuntimeCheckpoint(context.WithoutCancel(ctx), ""); e != nil {
				return e
			}
			if e = syncWitnessDirectory(w.path); e != nil {
				return e
			}
		}
		// Pin the same inode throughout the protected writer's lifetime.
		// Recheck the pre-write image after all witness operations.
		checked, e = checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || checked != before {
			return ErrIdentitySchemaFence
		}
		if e = writeSchemaFence(ctx, root, source, proof, target); e != nil {
			return e
		}

		// Known committed DDL, protected SQL handle closed. The remaining
		// checkpoint/publication path must not depend on caller cancellation.
		finish, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if e = syncWitnessDirectory(root); e != nil {
			return e
		}
		after, e := checkpointWithImages(finish, root, info, lease, source, nil)
		if e != nil || after.Digest == before.Digest || (target != nil && after != predicted) {
			return ErrIdentitySchemaFence
		}
		f, post, e := inspectFenceImage(finish, source)
		if e != nil {
			return e
		}
		actual, e := bindingFromImage(finish, source)
		if e != nil {
			return e
		}
		if (actual == nil) != (target == nil) || (actual != nil && *actual != *target) {
			return ErrReceiptIndexRequired
		}
		if !f || post != proof {
			return ErrIdentitySchemaFence
		}
		checked, e = checkpointWithImages(finish, root, info, lease, source, nil)
		if e != nil || checked != after {
			return ErrIdentitySchemaFence
		}
		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		// Reuse the exact witnessed runtime-checkpoint recovery protocol, but
		// only after this known commit and complete protected handle cleanup.
		if e = finish.Err(); e != nil {
			return e
		}
		if target == nil {
			if e = w.publishRuntimeCheckpoint(context.WithoutCancel(finish), after.Digest); e != nil {
				return e
			}
			if e = syncWitnessDirectory(w.path); e != nil {
				return e
			}
		}
		checked, e = checkpointWithLease(finish, root, info, lease)
		if e != nil || checked != after {
			return ErrIdentitySchemaFence
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = finish.Err(); e != nil {
			return e
		}
		if target != nil {
			if e = w.finishReceiptBinding(finish, after.Digest, predicted.Digest, target.MigratedReceipts); e != nil {
				return e
			}
		} else {
			if e = w.consumeRuntimeCheckpoint(context.WithoutCancel(finish), after.Digest); e != nil {
				return e
			}
			if e = syncWitnessDirectory(w.path); e != nil {
				return e
			}
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		version := 2
		if target != nil {
			version = 3
			if target.FullHistory {
				version = 4
			}
			if target.MigratedReceipts {
				version = 5
			}
			if target.MigratedDispositions {
				version = 6
			}
			if target.MigratedExchanges {
				version = 7
			}
			if target.MigratedOutbox {
				version = 8
			}
			if target.RolledHistory {
				version = 9
			}
		}
		result = wire.IdentitySchemaFenceStatus{Version: version, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: w.record.Digest, ReceiptIndexBinding: target}
		return nil
	})
	if err != nil {
		if started {
			err = errors.Join(ErrIdentitySchemaFenceUncertain, err)
		}
		return wire.IdentitySchemaFenceStatus{}, err
	}
	return result, nil
}

func writeSchemaFence(ctx context.Context, root string, source *os.File, proof fenceIdentityProof, binding *wire.ReceiptIndexBinding) (err error) {
	path := filepath.Join(root, "identity.db")
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if e = validateBackupHandle(backupFile{path, info}, source); e != nil {
		return e
	}
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(EXTRA)")
	q.Add("_pragma", "secure_delete(ON)")
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	// Close joins the dedicated connection before the pool and outer
	// source descriptor/installation lease can be released.
	conn, e := db.Conn(ctx)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	// Scrub newly freed cells so independent private preview and real
	// mutation do not depend on residual bytes in deleted B-tree pages.
	// This is NOT physical secure erasure of prior media or backup copies.
	var secure int
	if e = conn.QueryRowContext(ctx, "PRAGMA secure_delete").Scan(&secure); e != nil {
		return e
	}
	if secure != 1 {
		return ErrIdentitySchemaFence
	}
	if binding != nil {
		return enableReceiptBindingTx(ctx, conn, proof, *binding)
	}
	return enableSchemaFenceTx(ctx, conn, proof)
}

// Inspect only the exact clean independently witnessed bytes. No schema
// creation, witness admission, key export, or repair is permitted.
func IdentitySchemaFenceStatus(ctx context.Context, root, required string) (result wire.IdentitySchemaFenceStatus, err error) {
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before.Digest != w.record.Digest {
			return ErrIdentitySchemaFence
		}
		fenced, _, e := inspectFenceImage(ctx, source)
		if e != nil {
			return e
		}
		after, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before != after {
			return ErrIdentitySchemaFence
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		version := 1
		if fenced {
			version = 2
		}
		binding, e := bindingFromImage(ctx, source)
		if e != nil {
			return e
		}
		if binding != nil {
			version = 3
			if binding.FullHistory {
				version = 4
			}
			if binding.MigratedReceipts {
				version = 5
			}
			if binding.MigratedDispositions {
				version = 6
			}
			if binding.MigratedExchanges {
				version = 7
			}
			if binding.MigratedOutbox {
				version = 8
			}
			if binding.RolledHistory {
				version = 9
			}
			if binding.SegmentedHistory {
				version = 10
			}
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, binding); e != nil {
			return e
		}
		final, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || final != before {
			return ErrIdentitySchemaFence
		}
		result = wire.IdentitySchemaFenceStatus{Version: version, Fenced: fenced, Revision: w.record.Revision, CheckpointDigest: before.Digest, ReceiptIndexBinding: binding}
		return nil
	})
	if err != nil {
		return wire.IdentitySchemaFenceStatus{}, err
	}
	return result, nil
}

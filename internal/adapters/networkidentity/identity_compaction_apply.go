package networkidentity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

func compactionBinding(ctx context.Context, root string, w *witnessOwner, source *os.File) (*wire.ReceiptIndexBinding, fenceIdentityProof, error) {
	return verifiedMigratedBinding(ctx, root, w, source, compactionTransitionTable)
}

func verifiedMigratedBinding(ctx context.Context, root string, w *witnessOwner, source *os.File, marker string) (*wire.ReceiptIndexBinding, fenceIdentityProof, error) {

	fenced, proof, e := inspectFenceImage(ctx, source)
	if e != nil || !fenced {
		return nil, proof, ErrIdentityCompaction
	}
	b, e := bindingFromImage(ctx, source)
	if e != nil || b == nil || b.SegmentedHistory || !b.MigratedReceipts {
		return nil, proof, ErrIdentityCompaction
	}
	if e = checkReceiptPublicationPolicy(ctx, w, b); e != nil {
		return nil, proof, e
	}
	if w.record.State == "clean" {
		e = verifyRotationPreimage(ctx, root, w, source, *b)
	} else if w.record.State == "running" {
		if _, e = readExactTransition(ctx, w, marker); e != nil {
			return nil, proof, e
		}
		cfg := ReceiptIndexConfig{Directory: b.Directory, Revision: b.Revision}
		if cfg.Revision >= w.record.Revision {
			return nil, proof, ErrIdentityCompaction
		}
		idx, loadErr := loadReceiptIndexSnapshot(ctx, root, w, cfg)
		if loadErr != nil {
			return nil, proof, loadErr
		}
		if !matchesReceiptBinding(b, &cfg, idx) {
			return nil, proof, ErrIdentityCompaction
		}
		e = idx.reconcile(ctx, source)
	} else {
		return nil, proof, ErrIdentityCompaction
	}
	if e != nil {
		return nil, proof, e
	}
	return b, proof, nil
}
func verifyCompactedImage(ctx context.Context, root string, w *witnessOwner, source *os.File, b wire.ReceiptIndexBinding, proof fenceIdentityProof, logical [32]byte) error {
	actual, post, e := compactionBinding(ctx, root, w, source)
	if e != nil {
		return e
	}
	if *actual != b || post != proof {
		return ErrIdentityCompaction
	}
	digest, e := compactionLogicalDigest(ctx, source)
	if e != nil || digest != logical {
		return ErrIdentityCompaction
	}
	_, free, e := compactionPageStats(ctx, source)
	if e != nil || free != 0 {
		return ErrIdentityCompaction
	}
	return nil
}

func ApplyIdentityCompaction(ctx context.Context, root, required, expected, approved, replica string) (result wire.IdentityCompactionResult, err error) {
	if !wire.ValidBackupDigest(expected) || !wire.ValidBackupDigest(approved) || !filepath.IsAbs(replica) {
		return result, ErrIdentityCompaction
	}
	started := false
	stage := "preflight"
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() {
			if source != nil {
				e = errors.Join(e, source.Close())
			}
		}()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest || before.IdentityBytes > compactionIdentityLimit || before.IdentityBytes+before.MailboxBytes > compactionCombinedLimit {
			return ErrIdentityCompaction
		}
		b, proof, e := compactionBinding(ctx, root, w.witnessOwner, source)
		if e != nil {
			return e
		}
		logical, e := compactionLogicalDigest(ctx, source)
		if e != nil {
			return e
		}
		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			if e := vacuumIdentityImage(ctx, dir, f); e != nil {
				return e
			}
			return verifyCompactedImage(ctx, root, w.witnessOwner, f, *b, proof, logical)
		})
		if e != nil {
			return e
		}
		if after.Digest != approved || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrIdentityCompaction
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if e = verifyMigrationReplica(ctx, root, w.witnessOwner, *b, replica); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if after.IdentityBytes >= before.IdentityBytes {
			result = wire.IdentityCompactionResult{Revision: w.record.Revision, CheckpointDigest: before.Digest, IdentityBytes: before.IdentityBytes}
			return nil
		}
		if after.Digest == before.Digest {
			return ErrIdentityCompaction
		}
		if e = requireFenceIntegrity(ctx, w.db); e != nil {
			return e
		}
		pages, e := fencePageBudget(ctx, w.db, schemaFenceWitnessLimit, 512<<10)
		if e != nil {
			return e
		}
		si, e := source.Stat()
		if e != nil {
			return e
		}
		writable, e := openFenceWritable(filepath.Join(root, "identity.db"), si)
		if e != nil {
			return e
		}
		if e = source.Close(); e != nil {
			writable.Close()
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
		if e = w.promote(ctx, pages); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		started = true
		stage = "witness admission"
		if e = w.beginIdentityCompaction(ctx, after.Digest); e != nil {
			return e
		}
		stage = "witness sync"
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		stage = "prewrite checkpoint"
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return errors.Join(ErrIdentityCompaction, e)
		}
		stage = "vacuum"
		if e = vacuumIdentityImage(ctx, root, source); e != nil {
			return e
		}
		stage = "postwrite sync"
		finish, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if e = source.Sync(); e != nil {
			return e
		}
		if e = syncWitnessDirectory(root); e != nil {
			return e
		}
		stage = "postwrite checkpoint"
		checked, e = compactionCheckpoint(finish, root, info, lease, source)
		if e != nil || checked != after {
			return errors.Join(ErrIdentityCompaction, e)
		}
		stage = "postwrite logical verification"
		if e = verifyCompactedImage(finish, root, w.witnessOwner, source, *b, proof, logical); e != nil {
			return e
		}
		stage = "postwrite replica verification"
		if e = verifyMigrationReplica(finish, root, w.witnessOwner, *b, replica); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, source)
		if e != nil || checked != after {
			return ErrIdentityCompaction
		}
		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrIdentityCompaction
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = finish.Err(); e != nil {
			return e
		}
		stage = "witness finalization"
		if e = w.finishIdentityCompaction(finish, after.Digest, after.Digest); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		result = wire.IdentityCompactionResult{Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, IdentityBytes: after.IdentityBytes}
		return nil
	})
	if err != nil {
		result = wire.IdentityCompactionResult{}
		if started {
			err = errors.Join(ErrIdentityCompactionUncertain, fmt.Errorf("%s: %w", stage, err))
		}
	}
	return result, err
}

// Recovery never changes identity or mailbox bytes. Only the independently
// committed exact full preimage or postimage may consume this marker.
func RecoverIdentityCompaction(ctx context.Context, root, required string, revision int64, replica string) (result wire.IdentityCompactionResult, err error) {
	return recoverExactMutation(ctx, root, required, revision, replica, compactionTransitionTable)
}

func recoverExactMutation(ctx context.Context, root, required string, revision int64, replica, marker string) (result wire.IdentityCompactionResult, err error) {

	started := false
	defer func() {
		if err != nil {
			result = wire.IdentityCompactionResult{}
			if started {
				uncertain := ErrIdentityCompactionUncertain
				if marker == dispositionTransitionTable {
					uncertain = ErrDispositionMigrationUncertain
				}
				if marker == exchangeTransitionTable {
					uncertain = ErrExchangeMigrationUncertain
				}
				if marker == outboxTransitionTable {
					uncertain = ErrOutboxMigrationUncertain
				}
				err = errors.Join(uncertain, err)
			}
		}
	}()
	if revision <= 1 || revision == 1<<63-1 || !filepath.IsAbs(required) || !filepath.IsAbs(replica) {
		return result, ErrIdentityCompaction
	}
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil || path != required {
		return result, ErrIdentityCompaction
	}
	w, e := openFenceWitnessState(ctx, root, path, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.Revision != revision {
		return result, ErrIdentityCompaction
	}
	after, e := readExactTransition(ctx, w.witnessOwner, marker)
	if e != nil {
		return result, e
	}
	source, e := openFenceImage(root)
	if e != nil {
		return result, e
	}
	defer func() {
		if source != nil {
			err = errors.Join(err, source.Close())
		}
	}()
	snap, e := compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || (snap.Digest != w.record.Digest && snap.Digest != after) {
		return result, ErrIdentityCompaction
	}
	b, _, e := verifiedMigratedBinding(ctx, root, w.witnessOwner, source, marker)
	if e != nil {
		return result, e
	}
	if marker == outboxTransitionTable && (!b.MigratedExchanges || b.MigratedOutbox != (snap.Digest == after)) {
		return result, ErrHistoryIndex
	}
	if marker == exchangeTransitionTable && (b.MigratedOutbox || !b.MigratedDispositions || b.MigratedExchanges != (snap.Digest == after)) {
		return result, ErrHistoryIndex
	}
	if marker == dispositionTransitionTable && (b.MigratedExchanges || b.MigratedDispositions != (snap.Digest == after)) {
		return result, ErrHistoryIndex
	}
	pair, e := openMigrationReplicaPair(ctx, root, w.witnessOwner, *b, replica)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, pair.close()) }()
	if e = pair.verify(ctx); e != nil {
		return result, e
	}
	si, e := source.Stat()
	if e != nil {
		return result, e
	}
	writable, e := openFenceWritable(filepath.Join(root, "identity.db"), si)
	if e != nil {
		return result, e
	}
	if e = source.Close(); e != nil {
		writable.Close()
		source = nil
		return result, e
	}
	source = writable
	if e = source.Sync(); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(root); e != nil {
		return result, e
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
	checked, e := compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || checked != snap {
		return result, ErrIdentityCompaction
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	if e = pair.verify(ctx); e != nil {
		return result, e
	}
	checked, e = compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || checked != snap {
		return result, ErrIdentityCompaction
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	started = true
	if e = w.finishExactTransition(ctx, snap.Digest, after, marker); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	return wire.IdentityCompactionResult{Changed: snap.Digest == after, Revision: w.record.Revision, CheckpointDigest: snap.Digest, IdentityBytes: snap.IdentityBytes}, nil
}

package networkidentity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const segmentCompactionTransitionTable = "witness_segment_compaction"
const segmentCompactionTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_segment_compaction (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`

var ErrSegmentCompactionUncertain = errors.New("clipboard_segment_compaction_outcome_uncertain: inspect witness; recover only a running segment compaction")

func verifySegmentCompactionImage(ctx context.Context, source *os.File, h segmentAuthorityHead, proof fenceIdentityProof, idx *receiptIndex, logical [32]byte) error {
	fenced, p, e := inspectFenceImage(ctx, source)
	if e != nil || !fenced || p != proof {
		return ErrHistorySegments
	}
	if e = verifySegmentAppendImage(ctx, source, h, idx); e != nil {
		return e
	}
	got, e := compactionLogicalDigest(ctx, source)
	if e != nil || got != logical {
		return ErrIdentityCompaction
	}
	_, free, e := compactionPageStats(ctx, source)
	if e != nil || free != 0 {
		return ErrIdentityCompaction
	}
	return ctx.Err()
}
func predictSegmentCompaction(ctx context.Context, root string, source *os.File, before wire.BackupCheckpoint, h segmentAuthorityHead, proof fenceIdentityProof, idx *receiptIndex, logical [32]byte) (wire.BackupCheckpoint, error) {
	after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
		if e := vacuumIdentityImage(ctx, dir, f); e != nil {
			return e
		}
		return verifySegmentCompactionImage(ctx, f, h, proof, idx, logical)
	})
	if e != nil {
		return wire.BackupCheckpoint{}, e
	}
	if after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes || after.IdentityBytes > compactionIdentityLimit || after.IdentityBytes+after.MailboxBytes > compactionCombinedLimit {
		return wire.BackupCheckpoint{}, ErrIdentityCompaction
	}
	return after, nil
}
func PreviewSegmentCompaction(ctx context.Context, root, required, expected string) (result wire.IdentityCompactionPreview, err error) {
	if !wire.ValidBackupDigest(expected) {
		return result, ErrIdentityCompaction
	}
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrIdentityCompaction
		}
		h, proof, pair, idx, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, false)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, idx.closeRuntimeDisk(), pair.close()) }()
		if e = idx.reconcile(ctx, source); e != nil {
			return e
		}
		logical, e := compactionLogicalDigest(ctx, source)
		if e != nil {
			return e
		}
		page, free, e := compactionPageStats(ctx, source)
		if e != nil {
			return e
		}
		after, e := predictSegmentCompaction(ctx, root, source, before, h, proof, idx, logical)
		if e != nil {
			return e
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, h, false); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		result = wire.IdentityCompactionPreview{BeforeDigest: before.Digest, PreviewDigest: after.Digest, IdentityBytes: before.IdentityBytes, PreviewBytes: after.IdentityBytes, PageSize: page, FreePages: free, ReclaimableBytes: max(0, before.IdentityBytes-after.IdentityBytes)}
		return ctx.Err()
	})
	if err != nil {
		result = wire.IdentityCompactionPreview{}
	}
	return result, err
}
func checkSegmentMaintenanceHead(ctx context.Context, w *witnessOwner, h segmentAuthorityHead) error {
	actual, e := readSegmentAuthorityHead(ctx, w.db)
	if e != nil || actual == nil || *actual != h {
		return ErrHistorySegments
	}
	target := h.target()
	return checkReceiptPublicationPolicy(ctx, w, &target)
}
func ApplySegmentCompaction(ctx context.Context, root, required, expected, approved string) (result wire.IdentityCompactionResult, err error) {
	if !wire.ValidBackupDigest(expected) || !wire.ValidBackupDigest(approved) {
		return result, ErrIdentityCompaction
	}
	started, committed := false, false
	defer func() {
		if err != nil {
			result = wire.IdentityCompactionResult{}
			if committed {
				err = errors.Join(ErrSegmentAuthorityCommitted, err)
			} else if started {
				err = errors.Join(ErrSegmentCompactionUncertain, err)
			}
		}
	}()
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
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrIdentityCompaction
		}
		h, proof, pair, idx, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, true)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, idx.closeRuntimeDisk(), pair.close()) }()
		if e = idx.reconcile(ctx, source); e != nil {
			return e
		}
		logical, e := compactionLogicalDigest(ctx, source)
		if e != nil {
			return e
		}
		after, e := predictSegmentCompaction(ctx, root, source, before, h, proof, idx, logical)
		if e != nil {
			return e
		}
		if after.Digest != approved {
			return ErrIdentityCompaction
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, h, true); e != nil {
			return e
		}
		if e = pair.validatePinned(ctx); e != nil {
			return e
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
			e = errors.Join(e, writable.Close())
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
		if e = checkSegmentMaintenanceHead(ctx, w.witnessOwner, h); e != nil {
			return e
		}
		if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, h, true); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = pair.validatePinned(ctx); e != nil {
			return e
		}
		started = true
		if e = w.beginExactTransition(ctx, after.Digest, segmentCompactionTransitionTable); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrIdentityCompaction
		}
		if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, h, true); e != nil {
			return e
		}
		if e = vacuumIdentityImage(ctx, root, source); e != nil {
			return e
		}
		finish, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if e = source.Sync(); e != nil {
			return e
		}
		if e = syncWitnessDirectory(root); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, source)
		if e != nil || checked != after {
			return ErrIdentityCompaction
		}
		if e = verifySegmentCompactionImage(finish, source, h, proof, idx, logical); e != nil {
			return e
		}
		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		if e = pair.verifyRuntimeRuns(finish, root, w.witnessOwner, h, true); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrIdentityCompaction
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = checkSegmentMaintenanceHead(finish, w.witnessOwner, h); e != nil {
			return e
		}
		if e = pair.validatePinned(finish); e != nil {
			return e
		}
		if e = w.finishExactTransition(finish, after.Digest, after.Digest, segmentCompactionTransitionTable); e != nil {
			return e
		}
		committed = true
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		result = wire.IdentityCompactionResult{Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, IdentityBytes: after.IdentityBytes}
		return nil
	})
	return result, err
}
func RecoverSegmentCompaction(ctx context.Context, root, required string, revision int64) (result wire.IdentityCompactionResult, err error) {
	started, committed := false, false
	defer func() {
		if err != nil {
			result = wire.IdentityCompactionResult{}
			if committed {
				err = errors.Join(ErrSegmentAuthorityCommitted, err)
			} else if started {
				err = errors.Join(ErrSegmentCompactionUncertain, err)
			}
		}
	}()
	if revision <= 1 || revision == 1<<63-1 || !filepath.IsAbs(required) {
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
	after, e := readExactTransition(ctx, w.witnessOwner, segmentCompactionTransitionTable)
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
	h, _, pair, idx, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, idx.closeRuntimeDisk(), pair.close()) }()
	if e = idx.reconcile(ctx, source); e != nil {
		return result, e
	}
	if snap.Digest == after {
		_, free, e := compactionPageStats(ctx, source)
		if e != nil || free != 0 {
			return result, ErrIdentityCompaction
		}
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
		e = errors.Join(e, writable.Close())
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
	if e = checkSegmentMaintenanceHead(ctx, w.witnessOwner, h); e != nil {
		return result, e
	}
	if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, h, true); e != nil {
		return result, e
	}
	checked, e := compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || checked != snap {
		return result, ErrIdentityCompaction
	}
	if e = source.Close(); e != nil {
		source = nil
		return result, e
	}
	source = nil
	checked, e = compactionCheckpoint(ctx, root, info, lease, nil)
	if e != nil || checked != snap {
		return result, ErrIdentityCompaction
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	if e = pair.validatePinned(ctx); e != nil {
		return result, e
	}
	started = true
	if e = w.finishExactTransition(ctx, snap.Digest, after, segmentCompactionTransitionTable); e != nil {
		return result, e
	}
	committed = true
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	return wire.IdentityCompactionResult{Changed: snap.Digest == after, Revision: w.record.Revision, CheckpointDigest: snap.Digest, IdentityBytes: snap.IdentityBytes}, nil
}

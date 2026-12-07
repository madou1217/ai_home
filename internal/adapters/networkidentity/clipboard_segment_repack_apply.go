package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

func openRepackPair(ctx context.Context, root string, w *witnessOwner, prior, next segmentAuthorityHead, old *segmentAuthorityPair) (pair *segmentAuthorityPair, err error) {
	for _, path := range []string{next.Primary, next.Replica} {
		if path == prior.Primary || path == prior.Replica {
			return nil, ErrHistorySegments
		}
	}
	p, e := openSegmentAuthorityPair(ctx, root, w, next)
	if e != nil {
		return nil, e
	}
	defer func() {
		if pair == nil {
			err = errors.Join(err, p.close())
		}
	}()
	for _, a := range old.dirs {
		for _, b := range p.dirs {
			if e = independentSegmentDirs(a, b); e != nil {
				return nil, e
			}
		}
	}
	return p, nil
}

func writeRepackedBinding(ctx context.Context, dir string, f *os.File, proof fenceIdentityProof, prior, next segmentAuthorityHead) error {
	return rolloverImageTx(ctx, dir, f, func(tx *sql.Tx) error {
		fenced, p, e := verifyFenceTarget(ctx, tx)
		if e != nil || !fenced || p != proof {
			return ErrHistorySegments
		}
		old, e := readReceiptBinding(ctx, tx)
		if e != nil || old == nil || *old != prior.target() {
			return ErrHistorySegments
		}
		target := next.target()
		res, e := tx.ExecContext(ctx, "UPDATE main.clipboard_receipt_index_binding SET directory=?,revision=?,digest=? WHERE id=1 AND directory=? AND revision=? AND digest=?", target.Directory, target.Revision, target.Digest, old.Directory, old.Revision, old.Digest)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil || n != 1 {
			return ErrHistorySegments
		}
		fenced, p, e = verifyFenceTarget(ctx, tx)
		if e != nil || !fenced || p != proof {
			return ErrHistorySegments
		}
		b, e := readReceiptBinding(ctx, tx)
		if e != nil || b == nil || *b != target {
			return ErrHistorySegments
		}
		return ctx.Err()
	})
}

type repackSpools struct{ files []*os.File }

func (s *repackSpools) capture(root string) (io.Writer, error) {
	if len(s.files) >= segmentAppendGenerationLimit {
		return nil, ErrHistorySegments
	}
	f, e := CreatePrivateSpool(root)
	if e != nil {
		return nil, e
	}
	s.files = append(s.files, f)
	return f, nil
}
func (s *repackSpools) close() (err error) {
	for _, f := range s.files {
		err = errors.Join(err, f.Close())
	}
	s.files = nil
	return err
}
func (s *repackSpools) read(ctx context.Context, i int, r wire.MetadataArchiveRecord) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if i < 0 || i >= len(s.files) || !boundedRolloverRecord(r) {
		return nil, ErrHistorySegments
	}
	info, e := s.files[i].Stat()
	if e != nil || info.Size() != r.Bytes {
		return nil, ErrHistorySegments
	}
	b, e := io.ReadAll(io.NewSectionReader(s.files[i], 0, r.Bytes))
	if e != nil || int64(len(b)) != r.Bytes {
		return nil, ErrHistorySegments
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != r.Digest {
		return nil, ErrHistorySegments
	}
	return b, ctx.Err()
}

// Before publishing any new member, preflight every path in both copies,
// including later packs. Reuse only exact already staged orphan bytes.
// No historical member or mismatched file is deleted or overwritten.
func preflightRepack(ctx context.Context, pair *segmentAuthorityPair, plan wire.HistorySegmentRepackPreview, spools *repackSpools) error {
	if len(spools.files) != len(plan.Packs) {
		return ErrHistorySegments
	}
	for _, d := range pair.dirs {
		if e := checkFenceDirectoryWritable(d.path); e != nil {
			return e
		}
		for i, p := range plan.Packs {
			r := p.Manifest.Source
			if _, e := spools.read(ctx, i, r); e != nil {
				return e
			}
			for _, m := range p.Manifest.Segments {
				path := segmentFilename(d, r.Revision, m.Ordinal)
				if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
					continue
				} else if e != nil {
					return e
				}
				raw, e := readSegmentMember(ctx, d, path, m.Bytes)
				if e != nil || int64(len(raw)) != m.Bytes {
					return ErrHistorySegments
				}
				h := sha256.Sum256(raw)
				if hex.EncodeToString(h[:]) != m.Digest {
					return ErrHistorySegments
				}
			}
			path := segmentManifestFilename(d, r.Revision)
			if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
				continue
			} else if e != nil {
				return e
			}
			want, e := encodeSegmentManifest(p.Manifest)
			if e != nil {
				return e
			}
			raw, e := readSegmentMember(ctx, d, path, int64(len(want)))
			if e != nil || string(raw) != string(want) {
				return ErrHistorySegments
			}
		}
	}
	return ctx.Err()
}
func stageRepack(ctx context.Context, pair *segmentAuthorityPair, plan wire.HistorySegmentRepackPreview, spools *repackSpools) error {
	if e := preflightRepack(ctx, pair, plan, spools); e != nil {
		return e
	}
	for i, p := range plan.Packs {
		b, e := spools.read(ctx, i, p.Manifest.Source)
		if e != nil {
			return e
		}
		if e = stageSegmentAppend(ctx, pair, segmentAppendPlan{generation: wire.HistorySegmentGeneration{Source: p.Manifest.Source}, manifest: p.Manifest, encoded: b}); e != nil {
			return e
		}
	}
	return ctx.Err()
}

func verifyRepackPairs(ctx context.Context, root string, w *witnessOwner, old, next *segmentAuthorityPair, prior, h segmentAuthorityHead) error {
	if e := old.verifyRuntimeRuns(ctx, root, w, prior, true); e != nil {
		return e
	}
	if e := next.verifyRuntimeRuns(ctx, root, w, h, true); e != nil {
		return e
	}
	return errors.Join(old.validatePinned(ctx), next.validatePinned(ctx), ctx.Err())
}

func ApplySegmentRepack(ctx context.Context, root, required, expected, approved, primary, replica string) (result wire.IdentitySchemaFenceStatus, err error) {
	if !wire.ValidBackupDigest(expected) || !wire.ValidBackupDigest(approved) || !filepath.IsAbs(primary) || !filepath.IsAbs(replica) {
		return result, ErrHistorySegments
	}
	started, committed := false, false
	defer func() {
		if err != nil {
			result = wire.IdentitySchemaFenceStatus{}
			if committed {
				err = errors.Join(ErrSegmentAuthorityCommitted, err)
			} else if started {
				err = errors.Join(ErrSegmentAuthorityUncertain, err)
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
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest || w.record.Revision >= rolloverRevisionLimit {
			return ErrHistorySegments
		}
		prior, proof, old, idx, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, true)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, idx.closeRuntimeDisk(), old.close()) }()
		if e = verifySegmentAppendImage(ctx, source, prior, idx); e != nil {
			return e
		}
		var spools repackSpools
		defer func() { e = errors.Join(e, spools.close()) }()
		plan, e := buildSegmentRepack(ctx, root, w.witnessOwner, prior, old, idx, expected, w.record.Revision, metadataPublicationMode(), true, func() (io.Writer, error) { return spools.capture(root) })
		if e != nil || !plan.ReducesGenerations || plan.Digest != approved {
			return ErrHistorySegments
		}
		h, e := newRepackedHead(w.binding, prior, plan, primary, replica)
		if e != nil || h.target().Revision != w.record.Revision {
			return ErrHistorySegments
		}
		next, e := openRepackPair(ctx, root, w.witnessOwner, prior, h, old)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, next.close()) }()
		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			if e := writeRepackedBinding(ctx, dir, f, proof, prior, h); e != nil {
				return e
			}
			return verifySegmentAppendImage(ctx, f, h, idx)
		})
		if e != nil || after.Digest == before.Digest || after.IdentityBytes > compactionIdentityLimit || after.IdentityBytes+after.MailboxBytes > compactionCombinedLimit || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrHistorySegments
		}
		e = idx.closeRuntimeDisk()
		idx = nil
		if e != nil {
			return e
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = preflightRepack(ctx, next, plan, &spools); e != nil {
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
			source = nil
			return errors.Join(e, writable.Close())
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
		if e = checkSegmentMaintenanceHead(ctx, w.witnessOwner, prior); e != nil {
			return e
		}
		if e = stageRepack(ctx, next, plan, &spools); e != nil {
			return e
		}
		if e = spools.close(); e != nil {
			return e
		}
		if e = verifyRepackPairs(ctx, root, w.witnessOwner, old, next, prior, h); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		started = true
		if e = w.beginSegmentRepack(ctx, prior, h, approved, after.Digest); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = verifyRepackPairs(ctx, root, w.witnessOwner, old, next, prior, h); e != nil {
			return e
		}
		if e = writeRepackedBinding(ctx, root, source, proof, prior, h); e != nil {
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
			return ErrHistorySegments
		}
		newIndex, e := next.loadRuntimeRuns(finish, root, w.witnessOwner, h, true)
		if e != nil {
			return e
		}
		e = errors.Join(verifySegmentAppendImage(finish, source, h, newIndex), newIndex.closeRuntimeDisk())
		if e != nil {
			return e
		}
		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		if e = verifyRepackPairs(finish, root, w.witnessOwner, old, next, prior, h); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrHistorySegments
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		committed, e = w.finishSegmentRepack(finish, prior, h, approved, after.Digest, after.Digest)
		if e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		target := h.target()
		result = wire.IdentitySchemaFenceStatus{Version: 10, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, ReceiptIndexBinding: &target}
		return nil
	})
	return result, err
}

func recoverSegmentRepack(ctx context.Context, root string, info os.FileInfo, lease *os.File, w *fenceWitness, source *os.File, h segmentAuthorityHead, snap wire.BackupCheckpoint, after string, started, committed *bool) (result wire.IdentityCompactionResult, err error) {
	prior, approved, e := readSegmentRepackPrior(ctx, w.db, h, w.record)
	if e != nil {
		return result, e
	}
	old, e := openSegmentAuthorityPair(ctx, root, w.witnessOwner, prior)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, old.close()) }()
	next, e := openRepackPair(ctx, root, w.witnessOwner, prior, h, old)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, next.close()) }()
	idx, e := old.loadRuntimeRuns(ctx, root, w.witnessOwner, prior, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, idx.closeRuntimeDisk()) }()
	chosen := prior
	if snap.Digest == after {
		chosen = h
	}
	if e = verifySegmentAppendImage(ctx, source, chosen, idx); e != nil {
		return result, e
	}
	base, e := h.repackRecord()
	if e != nil {
		return result, e
	}
	plan, e := buildSegmentRepack(ctx, root, w.witnessOwner, prior, old, idx, w.record.Digest, w.record.Revision-1, base.PublicationMode, true, nil)
	if e != nil || plan.Digest != approved {
		return result, ErrHistorySegments
	}
	expected, e := newRepackedHead(w.binding, prior, plan, h.Primary, h.Replica)
	if e != nil || expected != h {
		return result, ErrHistorySegments
	}
	e = idx.closeRuntimeDisk()
	idx = nil
	if e != nil {
		return result, e
	}
	if e = verifyRepackPairs(ctx, root, w.witnessOwner, old, next, prior, h); e != nil {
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
	if e = errors.Join(writable.Sync(), writable.Close()); e != nil {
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
	if e = verifyRepackPairs(ctx, root, w.witnessOwner, old, next, prior, h); e != nil {
		return result, e
	}
	checked, e := compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || checked != snap {
		return result, ErrHistorySegments
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	*started = true
	*committed, e = w.finishSegmentRepack(ctx, prior, h, approved, snap.Digest, after)
	if e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	return wire.IdentityCompactionResult{Changed: snap.Digest == after, Revision: w.record.Revision, CheckpointDigest: snap.Digest, IdentityBytes: snap.IdentityBytes}, nil
}

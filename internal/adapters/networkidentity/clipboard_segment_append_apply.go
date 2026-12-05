package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

type segmentAppendPlan struct {
	head       segmentAuthorityHead
	generation wire.HistorySegmentGeneration
	manifest   wire.HistorySegmentManifest
	encoded    []byte
}

var errSegmentAppendEmpty = errors.New("clipboard_segment_append_no_eligible_delta")

// Reuse the original 256-row classifiers in bounded rounds. The local
// archived rows start empty (proved by prior reconciliation); per-generation
// principal quotas remain enforced by the original classifiers. Stop when
// no progress is possible; no repeated scanning of deferred-only approvals.
func classifySegmentAppend(ctx context.Context, tx *sql.Tx, at time.Time) error {
	for i := 0; i < 4; i++ {
		var r wire.DispositionArchiveResult
		if e := classifyDispositionBatch(ctx, tx, &r, true, func() time.Time { return at }); e != nil {
			return e
		}
		if r.Moved < dispositionArchiveBatch {
			break
		}
	}
	for i := 0; i < 16; i++ {
		before, e := exchangeArchiveSnapshot(ctx, tx)
		if e != nil {
			return e
		}
		r, e := archiveExchangeBatch(ctx, tx, before, before.Candidates, exchangeArchiveCandidates)
		if e != nil {
			return e
		}
		if r.Moved < exchangeArchiveBatch {
			break
		}
	}
	if _, e := confirmedArchiveSnapshot(ctx, tx); e != nil {
		return e
	}
	for i := 0; i < 16; i++ {
		var r wire.ReceiptArchiveResult
		if e := classifyReceiptBatch(ctx, tx, &r); e != nil {
			return e
		}
		if r.Moved < receiptArchiveBatch {
			break
		}
	}
	for i := 0; i < 16; i++ {
		var r wire.OutboxArchiveResult
		if e := classifyOutboxBatch(ctx, tx, &r); e != nil {
			return e
		}
		if r.Moved < outboxArchiveBatch {
			break
		}
	}
	return ctx.Err()
}

// Use the existing validated classifiers with fresh per-generation quotas;
// old membership is verified separately and never copied into the delta.
func segmentAppendMutation(ctx context.Context, dir string, f *os.File, proof fenceIdentityProof, prior segmentAuthorityHead, template wire.MetadataArchiveRecord, binding string, at time.Time, expected *segmentAppendPlan) (plan segmentAppendPlan, err error) {
	err = rolloverImageTx(ctx, dir, f, func(tx *sql.Tx) error {
		fenced, p, e := verifyFenceTarget(ctx, tx)
		if e != nil || !fenced || p != proof {
			return ErrHistorySegments
		}
		old, e := readReceiptBinding(ctx, tx)
		if e != nil || old == nil || *old != prior.target() {
			return ErrHistorySegments
		}
		if e = classifySegmentAppend(ctx, tx, at); e != nil {
			return e
		}
		r := template
		var encoded rolloverBuffer
		if e = exportMetadataRowsFromQuery(ctx, tx, binding, &r, &encoded); e != nil {
			return e
		}
		if r.Counts == [5]int64{} {
			return errSegmentAppendEmpty
		}
		if !boundedRolloverRecord(r) {
			return ErrHistorySegments
		}
		delta := newSegmentChainDelta(nil, [5]int64{}, 0)
		parser := &archiveLookupParser{ctx: ctx, binding: binding, record: r, key: archiveLookupKey{kind: 3}, rowSink: delta.row}
		if _, e = parser.Write(encoded.Bytes()); e != nil {
			return e
		}
		if _, e = parser.finish(); e != nil {
			return e
		}
		if e = delta.finish(r); e != nil {
			return e
		}
		split := newHistorySplitter(ctx, r, nil)
		if _, e = split.Write(encoded.Bytes()); e != nil {
			return e
		}
		m, e := split.finish()
		if e != nil {
			return e
		}
		raw, e := encodeSegmentManifest(m)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(raw)
		g := wire.HistorySegmentGeneration{Source: r, ManifestDigest: hex.EncodeToString(sum[:]), PreviousDigest: old.Digest, DeltaCounts: delta.added, DeltaBytes: delta.bytes, DeltaDigest: hex.EncodeToString(delta.hash.Sum(nil))}
		g.Digest, e = segmentAppendCommitment(binding, g)
		if e != nil {
			return e
		}
		head, e := prior.extend(g)
		if e != nil {
			return e
		}
		plan = segmentAppendPlan{head, g, m, encoded.Bytes()}
		if expected != nil && (expected.head != head || expected.generation != g || !bytes.Equal(expected.encoded, plan.encoded)) {
			return ErrHistorySegments
		}
		if e = purgeRolloverDelta(ctx, tx, r.Counts); e != nil {
			return e
		}
		target := head.target()
		res, e := tx.ExecContext(ctx, "UPDATE main.clipboard_receipt_index_binding SET revision=?,digest=? WHERE id=1 AND directory=? AND revision=? AND digest=?", target.Revision, target.Digest, old.Directory, old.Revision, old.Digest)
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
		actual, e := readReceiptBinding(ctx, tx)
		if e != nil || actual == nil || *actual != target {
			return ErrHistorySegments
		}
		if time.Now().Unix() < at.Unix() {
			return ErrHistorySegments
		}
		return ctx.Err()
	})
	if err != nil {
		return segmentAppendPlan{}, err
	}
	return plan, nil
}

// Derive a full typed delta only from the canonical private output.
func segmentAppendTyped(ctx context.Context, binding string, p segmentAppendPlan) (*receiptIndex, error) {
	idx := &receiptIndex{entries: make(map[receiptIndexKey]receiptIndexEntry)}
	parser := &archiveLookupParser{ctx: ctx, binding: binding, record: p.generation.Source, key: archiveLookupKey{kind: 3}, historySink: idx.history.collect}
	parser.receiptSink = func(sender, id string, digest []byte, expiry int64) error {
		k := receiptIndexKey{sender, id}
		if _, ok := idx.entries[k]; ok {
			return ErrHistorySegments
		}
		v := receiptIndexEntry{expiry: expiry}
		copy(v.digest[:], digest)
		idx.entries[k] = v
		return nil
	}
	if _, e := parser.Write(p.encoded); e != nil {
		return nil, e
	}
	if _, e := parser.finish(); e != nil {
		return nil, e
	}
	idx.history.exchange = parser.exchange
	return idx, nil
}
func verifySegmentAppendImage(ctx context.Context, f *os.File, h segmentAuthorityHead, idx *receiptIndex) error {
	b, e := bindingFromImage(ctx, f)
	if e != nil || b == nil || *b != h.target() {
		return ErrHistorySegments
	}
	return idx.reconcile(ctx, f)
}

// Existing exact staged bytes may be reused after a pre-marker failure.
// No overwrite or cleanup of an unknown file. Preflight both copies
// before creating any member, publish manifests after the parts.
func stageSegmentAppend(ctx context.Context, pair *segmentAuthorityPair, plan segmentAppendPlan) error {
	r := plan.generation.Source
	type member struct {
		path    string
		data    []byte
		missing bool
	}
	var sets [2][]member
	for i, d := range pair.dirs {
		if e := checkFenceDirectoryWritable(d.path); e != nil {
			return e
		}
		splitter := newHistorySplitter(ctx, r, func(part wire.HistorySegmentRecord, b []byte) error {
			sets[i] = append(sets[i], member{path: segmentFilename(d, r.Revision, part.Ordinal), data: bytes.Clone(b)})
			return nil
		})
		if _, e := splitter.Write(plan.encoded); e != nil {
			return e
		}
		m, e := splitter.finish()
		if e != nil {
			return e
		}
		raw, e := encodeSegmentManifest(m)
		if e != nil {
			return e
		}
		expected, e := encodeSegmentManifest(plan.manifest)
		if e != nil || !bytes.Equal(raw, expected) {
			return ErrHistorySegments
		}
		sets[i] = append(sets[i], member{path: segmentManifestFilename(d, r.Revision), data: raw})
		for j := range sets[i] {
			x := &sets[i][j]
			if _, e := os.Lstat(x.path); errors.Is(e, os.ErrNotExist) {
				x.missing = true
				continue
			} else if e != nil {
				return e
			}
			actual, e := readSegmentMember(ctx, d, x.path, int64(len(x.data)))
			if e != nil || !bytes.Equal(actual, x.data) {
				return ErrHistorySegments
			}
		}
	}
	// Bound all pinned files before staging. Predecessor members are already pinned.
	for i := range pair.dirs {
		n := len(pair.pinned[i]) + len(sets[i])
		for _, child := range pair.children {
			n += len(child.pinned[i])
		}
		if n > segmentAppendPinnedLimit {
			return ErrHistorySegments
		}
	}
	for i, d := range pair.dirs {
		for _, x := range sets[i] {
			if x.missing {
				if e := writeSegmentBytes(ctx, d, x.path, x.data); e != nil {
					return e
				}
			}
		}
	}
	return ctx.Err()
}

// Append is an explicit offline operation authorized by the exact trusted
// current checkpoint. The classified delta is computed on a private copy,
// staged and independently verified, and reproduced exactly before purge.
func AppendSegmentAuthority(ctx context.Context, root, required, expected string) (result wire.IdentitySchemaFenceStatus, err error) {
	if !wire.ValidBackupDigest(expected) {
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
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrHistorySegments
		}
		b, e := bindingFromImage(ctx, source)
		if e != nil || b == nil || !b.SegmentedHistory {
			return ErrHistorySegments
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, b); e != nil {
			return e
		}
		h, e := readSegmentAuthorityHead(ctx, w.db)
		if e != nil || h == nil || h.target() != *b {
			return ErrHistorySegments
		}
		if w.record.Revision <= b.Revision || w.record.Revision >= rolloverRevisionLimit {
			return ErrHistorySegments
		}
		catalog, e := archiveCatalog(ctx, w.witnessOwner)
		if e != nil {
			return e
		}
		for _, r := range catalog {
			if r.Revision == w.record.Revision {
				return ErrHistorySegments
			}
		}
		log, e := h.generations()
		if e != nil || len(log)+1 >= segmentAppendGenerationLimit {
			return ErrHistorySegments
		}
		fenced, proof, e := inspectFenceImage(ctx, source)
		if e != nil || !fenced {
			return ErrHistorySegments
		}
		pair, e := openSegmentAuthorityPair(ctx, root, w.witnessOwner, *h)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, pair.close()) }()
		prior, e := pair.loadRuntimeRuns(ctx, root, w.witnessOwner, *h, true)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, prior.closeRuntimeDisk()) }()
		if e = verifySegmentAppendImage(ctx, source, *h, prior); e != nil {
			return e
		}
		template := wire.MetadataArchiveRecord{Version: 1, Revision: w.record.Revision, CheckpointDigest: before.Digest, PublicationMode: metadataPublicationMode()}
		at := time.Now()
		var plan segmentAppendPlan
		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			var e error
			plan, e = segmentAppendMutation(ctx, dir, f, proof, *h, template, w.binding, at, nil)
			if e != nil {
				return e
			}
			if e = pair.budget(plan.head); e != nil {
				return e
			}
			delta, e := segmentAppendTyped(ctx, w.binding, plan)
			if e != nil {
				return e
			}
			return verifyPredictedSegmentAppend(ctx, root, f, prior, delta, plan)

		})
		if e != nil {
			return e
		}
		e = prior.closeRuntimeDisk()
		prior = nil
		if e != nil {
			return e
		}
		if after.Digest == before.Digest || after.IdentityBytes > compactionIdentityLimit || after.IdentityBytes+after.MailboxBytes > compactionCombinedLimit || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrHistorySegments
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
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
		if e = stageSegmentAppend(ctx, pair, plan); e != nil {
			return e
		}
		idx, e := pair.loadRuntimeRuns(ctx, root, w.witnessOwner, plan.head, true)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, idx.closeRuntimeDisk()) }()
		if e = pair.validatePinned(ctx); e != nil {
			return e
		}
		if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, plan.head, true); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = pair.validatePinned(ctx); e != nil {
			return e
		}
		started = true
		if e = w.beginSegmentAuthority(ctx, plan.head, after.Digest); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, plan.head, true); e != nil {
			return e
		}
		if _, e = segmentAppendMutation(ctx, root, source, proof, *h, template, w.binding, at, &plan); e != nil {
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
		if e = verifySegmentAppendImage(finish, source, plan.head, idx); e != nil {
			return e
		}
		e = idx.closeRuntimeDisk()
		idx = nil
		if e != nil {
			return e
		}

		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrHistorySegments
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = pair.verifyRuntimeRuns(finish, root, w.witnessOwner, plan.head, true); e != nil {
			return e
		}
		if e = pair.validatePinned(finish); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrHistorySegments
		}
		if e = w.finishSegmentAuthority(finish, plan.head, after.Digest, after.Digest); e != nil {
			return e
		}
		committed = true
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		target := plan.head.target()
		result = wire.IdentitySchemaFenceStatus{Version: 10, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, ReceiptIndexBinding: &target}
		return nil
	})
	return result, err
}

func recoverSegmentAppend(ctx context.Context, root string, info os.FileInfo, lease *os.File, w *fenceWitness, source *os.File, h segmentAuthorityHead, snap wire.BackupCheckpoint, after string, started, committed *bool) (result wire.IdentityCompactionResult, err error) {
	if !h.pendingAppend(w.record.Revision-1, w.record.Digest) {
		return result, ErrHistorySegments
	}
	prior, e := h.previous()
	if e != nil {
		return result, e
	}
	pair, e := openSegmentAuthorityPair(ctx, root, w.witnessOwner, h)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, pair.close()) }()
	idx, e := pair.loadRuntimeRuns(ctx, root, w.witnessOwner, h, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, idx.closeRuntimeDisk()) }()
	chosen := h
	if snap.Digest != after {
		chosen = prior
		e = idx.closeRuntimeDisk()
		idx = nil
		if e != nil {
			return result, e
		}
		idx, e = pair.loadRuntimeRuns(ctx, root, w.witnessOwner, prior, true)
		if e != nil {
			return result, e
		}
	}
	if e = verifySegmentAppendImage(ctx, source, chosen, idx); e != nil {
		return result, e
	}
	e = idx.closeRuntimeDisk()
	idx = nil
	if e != nil {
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
	if e = pair.verifyRuntimeRuns(ctx, root, w.witnessOwner, h, true); e != nil {
		return result, e
	}
	checked, e := compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || checked != snap {
		return result, ErrHistorySegments
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	if e = pair.validatePinned(ctx); e != nil {
		return result, e
	}
	*started = true
	if e = w.finishSegmentAuthority(ctx, h, snap.Digest, after); e != nil {
		return result, e
	}
	*committed = true
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	return wire.IdentityCompactionResult{Changed: snap.Digest == after, Revision: w.record.Revision, CheckpointDigest: snap.Digest, IdentityBytes: snap.IdentityBytes}, nil
}

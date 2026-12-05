package networkidentity

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrHistoryRolloverUncertain = errors.New("clipboard_history_rollover_outcome_uncertain: inspect witness and use history-rollover-recover; never retry blindly")

type rolloverPlan struct {
	record  wire.MetadataArchiveRecord
	target  wire.ReceiptIndexBinding
	idx     *receiptIndex
	encoded []byte
}

func rolloverMutation(ctx context.Context, dir string, f *os.File, old wire.ReceiptIndexBinding, proof fenceIdentityProof, prior rolloverRows, template wire.MetadataArchiveRecord, binding, approved string, at time.Time) (plan rolloverPlan, err error) {
	err = rolloverImageTx(ctx, dir, f, func(tx *sql.Tx) error {
		fenced, p, e := verifyFenceTarget(ctx, tx)
		if e != nil || !fenced || p != proof {
			return ErrHistoryRolloverPreview
		}
		actual, e := readReceiptBinding(ctx, tx)
		if e != nil || actual == nil || *actual != old {
			return ErrHistoryRolloverPreview
		}
		if _, e = classifyRollover(ctx, tx, at, prior); e != nil {
			return e
		}
		deltaRecord := template
		var deltaBytes rolloverBuffer
		if e = exportMetadataRowsFromQuery(ctx, tx, binding, &deltaRecord, &deltaBytes); e != nil {
			return e
		}
		if deltaRecord.Counts == [5]int64{} {
			return ErrHistoryRolloverPreview
		}
		delta, e := parseRolloverRows(ctx, binding, deltaRecord, func(dst io.Writer) error { _, e := dst.Write(deltaBytes.Bytes()); return e })
		if e != nil {
			return e
		}
		r := template
		var encoded rolloverBuffer
		idx, e := mergeRollover(ctx, binding, prior, delta, &r, &encoded)
		if e != nil {
			return e
		}
		if r.Digest != approved {
			return ErrHistoryRolloverPreview
		}
		if e = purgeRolloverDelta(ctx, tx, deltaRecord.Counts); e != nil {
			return e
		}
		target := old
		target.RolledHistory = true
		target.Revision = r.Revision
		target.Digest = r.Digest
		if target.Revision <= old.Revision {
			return ErrHistoryRolloverPreview
		}
		res, e := tx.ExecContext(ctx, "UPDATE main.clipboard_receipt_index_binding SET revision=?,digest=? WHERE id=1 AND directory=? AND revision=? AND digest=?", target.Revision, target.Digest, old.Directory, old.Revision, old.Digest)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil || n != 1 {
			return ErrHistoryRolloverPreview
		}
		if !old.RolledHistory {
			if _, e = tx.ExecContext(ctx, "DROP INDEX main.device_identity"); e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, rolledHistoryFenceIndexSQL); e != nil {
				return e
			}
		}
		fenced, p, e = verifyFenceTarget(ctx, tx)
		if e != nil || !fenced || p != proof {
			return ErrHistoryRolloverPreview
		}
		actual, e = readReceiptBinding(ctx, tx)
		if e != nil || actual == nil || *actual != target {
			return ErrHistoryRolloverPreview
		}
		if time.Now().Unix() < at.Unix() {
			return ErrHistoryRolloverPreview
		}
		plan = rolloverPlan{r, target, idx, encoded.Bytes()}
		return ctx.Err()
	})
	if err != nil {
		return rolloverPlan{}, err
	}
	if e := verifyRolloverTarget(ctx, f, proof, plan); e != nil {
		return rolloverPlan{}, e
	}
	return plan, nil
}
func verifyRolloverTarget(ctx context.Context, f *os.File, proof fenceIdentityProof, p rolloverPlan) error {
	fenced, actual, e := inspectFenceImage(ctx, f)
	if e != nil || !fenced || actual != proof {
		return ErrHistoryRolloverPreview
	}
	b, e := bindingFromImage(ctx, f)
	if e != nil || b == nil || *b != p.target {
		return ErrHistoryRolloverPreview
	}
	return p.idx.reconcile(ctx, f)
}

// New files share the two existing leased directories, not the old file
// identities. Unregistered partial files are never overwritten or deleted.
// Exact previously staged bytes may be reused.
type rolloverCandidatePair struct{ pair migrationArchivePair }

func openRolloverCandidate(ctx context.Context, old *migrationArchivePair, r wire.MetadataArchiveRecord, data []byte) (result *rolloverCandidatePair, err error) {
	p := &rolloverCandidatePair{pair: migrationArchivePair{record: r}}
	defer func() {
		if result == nil {
			err = errors.Join(err, p.close())
		}
	}()
	// Validate and pin ALL existing destinations before creating either.
	// A deterministic mismatch must not leave a new file in the other
	// directory. Only interruption/race during actual staging can do so.
	for i, x := range old.entries {
		d := x.dir
		p.pair.entries[i].dir = d
		if e := d.validate(); e != nil {
			return nil, e
		}
		if _, e := os.Lstat(d.filename(r.Revision)); errors.Is(e, os.ErrNotExist) && data != nil {
			continue
		} else if e != nil {
			return nil, e
		}
		f, info, e := openMigrationArchive(d, r)
		if e != nil {
			return nil, e
		}
		p.pair.entries[i].file = f
		p.pair.entries[i].info = info
		if e = verifyArchiveHandle(ctx, d, r, info, f, nil); e != nil {
			return nil, e
		}
		for _, prior := range old.entries {
			if os.SameFile(info, prior.info) {
				return nil, ErrHistoryRolloverPreview
			}
		}
	}
	if a, b := p.pair.entries[0].info, p.pair.entries[1].info; a != nil && b != nil && os.SameFile(a, b) {
		return nil, ErrHistoryRolloverPreview
	}
	for _, x := range p.pair.entries {
		if x.file == nil {
			if e := checkFenceDirectoryWritable(x.dir.path); e != nil {
				return nil, e
			}
		}
	}
	for i, x := range p.pair.entries {
		if x.file != nil {
			continue
		}
		if data == nil {
			return nil, ErrHistoryRolloverPreview
		}
		if e := writeArchiveFile(x.dir, r.Revision, func(f *os.File) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			n, e := f.Write(data)
			if e == nil && n != len(data) {
				return io.ErrShortWrite
			}
			return e
		}); e != nil {
			return nil, e
		}
		f, info, e := openMigrationArchive(x.dir, r)
		if e != nil {
			return nil, e
		}
		p.pair.entries[i].file = f
		p.pair.entries[i].info = info
		for _, prior := range old.entries {
			if os.SameFile(info, prior.info) {
				return nil, ErrHistoryRolloverPreview
			}
		}
	}
	if os.SameFile(p.pair.entries[0].info, p.pair.entries[1].info) {
		return nil, ErrHistoryRolloverPreview
	}
	if e := p.pair.verify(ctx); e != nil {
		return nil, e
	}
	return p, nil
}
func (p *rolloverCandidatePair) close() (err error) {
	for _, x := range p.pair.entries {
		if x.file != nil {
			err = errors.Join(err, x.file.Close())
		}
	}
	return err
}
func readRolloverPair(ctx context.Context, p *migrationArchivePair, binding string) (rolloverRows, error) {
	return parseRolloverRows(ctx, binding, p.record, func(dst io.Writer) error {
		x := p.entries[0]
		return verifyArchiveHandle(ctx, x.dir, p.record, x.info, x.file, dst)
	})
}
func verifyRolloverInclusion(ctx context.Context, old, next rolloverRows) error {
	if len(next.rows) <= len(old.rows) {
		return ErrHistoryRolloverPreview
	}
	j := 0
	for _, x := range old.rows {
		if e := ctx.Err(); e != nil {
			return e
		}
		for j < len(next.rows) && rolloverLess(next.rows[j], x) {
			j++
		}
		if j >= len(next.rows) || !bytes.Equal(x.raw, next.rows[j].raw) {
			return ErrHistoryRolloverPreview
		}
		j++
	}
	return nil
}
func verifyRolloverPairs(ctx context.Context, old *migrationArchivePair, next *rolloverCandidatePair, binding string) error {
	if e := old.verify(ctx); e != nil {
		return e
	}
	if e := next.pair.verify(ctx); e != nil {
		return e
	}
	a, e := readRolloverPair(ctx, old, binding)
	if e != nil {
		return e
	}
	b, e := readRolloverPair(ctx, &next.pair, binding)
	if e != nil {
		return e
	}
	return verifyRolloverInclusion(ctx, a, b)
}
func ApplyHistoryRollover(ctx context.Context, root, required, expected, approved, replica string, classificationTime int64) (result wire.IdentitySchemaFenceStatus, err error) {
	if !wire.ValidBackupDigest(expected) || !wire.ValidBackupDigest(approved) || !filepath.IsAbs(replica) || classificationTime <= 0 || classificationTime > time.Now().Unix() {
		return result, ErrHistoryRolloverPreview
	}
	started := false
	defer func() {
		if err != nil {
			result = wire.IdentitySchemaFenceStatus{}
			if started {
				err = errors.Join(ErrHistoryRolloverUncertain, err)
			}
		}
	}()
	at := time.Unix(classificationTime, 0)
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
			return ErrHistoryRolloverPreview
		}
		// Bound the catalog-certified archive BEFORE loading its in-memory index.
		b, e := bindingFromImage(ctx, source)
		if e != nil || b == nil || b.SegmentedHistory || !b.MigratedOutbox {
			return ErrHistoryRolloverPreview
		}
		record, e := findArchive(ctx, w.witnessOwner, b.Revision)
		if e != nil || !boundedRolloverRecord(record) || record.Digest != b.Digest {
			return ErrHistoryRolloverPreview
		}
		b, proof, e := verifiedMigratedBinding(ctx, root, w.witnessOwner, source, rolloverTransitionTable)
		if e != nil || b == nil || b.SegmentedHistory || !b.MigratedOutbox {
			return ErrHistoryRolloverPreview
		}

		catalog, e := archiveCatalog(ctx, w.witnessOwner)
		if e != nil || len(catalog) >= metadataArchiveLimit || w.record.Revision <= b.Revision || w.record.Revision >= rolloverRevisionLimit {
			return ErrHistoryRolloverPreview
		}
		for _, r := range catalog {
			if r.Revision == w.record.Revision {
				return ErrHistoryRolloverPreview
			}
		}
		old, e := openMigrationReplicaPair(ctx, root, w.witnessOwner, *b, replica)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, old.close()) }()
		if e = old.verify(ctx); e != nil {
			return e
		}
		prior, e := readRolloverPair(ctx, old, w.binding)
		if e != nil {
			return e
		}
		template := wire.MetadataArchiveRecord{Version: 1, Revision: w.record.Revision, CheckpointDigest: before.Digest, PublicationMode: metadataPublicationMode()}
		var plan rolloverPlan
		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			var e error
			plan, e = rolloverMutation(ctx, dir, f, *b, proof, prior, template, w.binding, approved, at)
			return e
		})
		if e != nil {
			return e
		}
		if after.Digest == before.Digest || after.IdentityBytes > compactionIdentityLimit || after.IdentityBytes+after.MailboxBytes > compactionCombinedLimit || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrHistoryRolloverPreview
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryRolloverPreview
		}
		pages, e := fencePageBudget(ctx, w.db, schemaFenceWitnessLimit, 64<<10)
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
		// All protected writable-handle and directory preconditions are
		// established before creating any archive candidate file.
		if e = old.verify(ctx); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryRolloverPreview
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		next, e := openRolloverCandidate(ctx, old, plan.record, plan.encoded)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, next.close()) }()
		if e = verifyRolloverPairs(ctx, old, next, w.binding); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryRolloverPreview
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		started = true
		if e = w.beginRollover(ctx, record, plan.record, after.Digest); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		if e = verifyRolloverMarker(ctx, w.witnessOwner, after.Digest, record, plan.record); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistoryRolloverPreview
		}
		if e = verifyRolloverPairs(ctx, old, next, w.binding); e != nil {
			return e
		}
		actual, e := rolloverMutation(ctx, root, source, *b, proof, prior, template, w.binding, approved, at)
		if e != nil {
			return e
		}
		if actual.record != plan.record || actual.target != plan.target || !bytes.Equal(actual.encoded, plan.encoded) {
			return ErrHistoryRolloverPreview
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
			return ErrHistoryRolloverPreview
		}
		if e = verifyRolloverTarget(finish, source, proof, plan); e != nil {
			return e
		}
		if e = verifyRolloverPairs(finish, old, next, w.binding); e != nil {
			return e
		}
		if e = source.Close(); e != nil {
			source = nil
			return e
		}
		source = nil
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrHistoryRolloverPreview
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = verifyRolloverPairs(finish, old, next, w.binding); e != nil {
			return e
		}
		if e = verifyRolloverMarker(finish, w.witnessOwner, after.Digest, record, plan.record); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, nil)
		if e != nil || checked != after {
			return ErrHistoryRolloverPreview
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = finish.Err(); e != nil {
			return e
		}
		if e = w.finishExactTransition(finish, after.Digest, after.Digest, rolloverTransitionTable); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		result = wire.IdentitySchemaFenceStatus{Version: 9, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, ReceiptIndexBinding: &plan.target}
		return nil
	})
	return result, err
}

// Recovery can only finalize an exact precommitted image. Both registered
// generations must still have two independent, verified copies. A preimage
// outcome leaves the staged catalog entry unbound (never silently deleted).
func RecoverHistoryRollover(ctx context.Context, root, required string, revision int64, replica string) (result wire.IdentityCompactionResult, err error) {
	if revision <= 1 || revision == 1<<63-1 || !filepath.IsAbs(required) || !filepath.IsAbs(replica) {
		return result, ErrHistoryRolloverPreview
	}
	started := false
	defer func() {
		if err != nil {
			result = wire.IdentityCompactionResult{}
			if started {
				err = errors.Join(ErrHistoryRolloverUncertain, err)
			}
		}
	}()
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil || path != required {
		return result, ErrHistoryRolloverPreview
	}
	w, e := openFenceWitnessState(ctx, root, path, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.Revision != revision {
		return result, ErrHistoryRolloverPreview
	}
	after, oldRecord, nextRecord, e := readRolloverTransition(ctx, w.witnessOwner)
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
		return result, ErrHistoryRolloverPreview
	}
	b, _, e := verifiedMigratedBinding(ctx, root, w.witnessOwner, source, rolloverTransitionTable)
	if e != nil || b == nil || b.SegmentedHistory || !b.MigratedOutbox {
		return result, ErrHistoryRolloverPreview
	}
	expected := oldRecord
	if snap.Digest == after {
		expected = nextRecord
		if !b.RolledHistory {
			return result, ErrHistoryRolloverPreview
		}
	}
	if b.Revision != expected.Revision || b.Digest != expected.Digest {
		return result, ErrHistoryRolloverPreview
	}
	oldBinding := *b
	oldBinding.Revision = oldRecord.Revision
	oldBinding.Digest = oldRecord.Digest
	old, e := openMigrationReplicaPair(ctx, root, w.witnessOwner, oldBinding, replica)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, old.close()) }()
	next, e := openRolloverCandidate(ctx, old, nextRecord, nil)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, next.close()) }()
	if e = verifyRolloverPairs(ctx, old, next, w.binding); e != nil {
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
	if e = verifyRolloverPairs(ctx, old, next, w.binding); e != nil {
		return result, e
	}
	if e = source.Close(); e != nil {
		source = nil
		return result, e
	}
	source = nil
	checked, e := compactionCheckpoint(ctx, root, info, lease, nil)
	if e != nil || checked != snap {
		return result, ErrHistoryRolloverPreview
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	if e = verifyRolloverPairs(ctx, old, next, w.binding); e != nil {
		return result, e
	}
	if e = verifyRolloverMarker(ctx, w.witnessOwner, after, oldRecord, nextRecord); e != nil {
		return result, e
	}
	checked, e = compactionCheckpoint(ctx, root, info, lease, nil)
	if e != nil || checked != snap {
		return result, ErrHistoryRolloverPreview
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	started = true
	if e = w.finishExactTransition(ctx, snap.Digest, after, rolloverTransitionTable); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	return wire.IdentityCompactionResult{Changed: snap.Digest == after, Revision: w.record.Revision, CheckpointDigest: snap.Digest, IdentityBytes: snap.IdentityBytes}, nil
}

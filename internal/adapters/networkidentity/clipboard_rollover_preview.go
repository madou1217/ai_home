package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

// Deliberately bounded first preview implementation. These are inputs and
// encoded bytes, not a process RSS limit. Refuse larger histories rather
// than materialize an unbounded archive or silently truncate a generation.
const rolloverByteLimit int64 = 16 << 20
const rolloverRowLimit int64 = 65536

// Reserve a running and clean transition plus one additional revision.
const rolloverRevisionLimit int64 = (1<<63 - 1) - 2

var ErrHistoryRolloverPreview = errors.New("clipboard_history_rollover_preview_invalid")

type rolloverRow struct {
	kind     int
	node, id string
	number   int64
	raw      []byte
}
type rolloverRows struct {
	rows []rolloverRow
	size int64
}

func (s *rolloverRows) collect(kind int, v []any) error {
	if int64(len(s.rows)) >= rolloverRowLimit {
		return ErrHistoryRolloverPreview
	}
	raw, e := json.Marshal(struct {
		Table  string `json:"table"`
		Values []any  `json:"values"`
	}{metadataQueries[kind].name, v})
	if e != nil {
		return e
	}
	if int64(len(raw)+1) > rolloverByteLimit-s.size {
		return ErrHistoryRolloverPreview
	}
	r := rolloverRow{kind: kind, node: v[0].(string), raw: raw}
	if kind == 0 {
		r.number = v[1].(int64)
	} else {
		r.id = v[1].(string)
	}
	if kind == 4 {
		r.number = v[2].(int64)
	}
	s.rows = append(s.rows, r)
	s.size += int64(len(raw) + 1)
	return nil
}
func rolloverLess(a, b rolloverRow) bool {
	if a.kind != b.kind {
		return a.kind < b.kind
	}
	if a.kind == 4 {
		return a.number < b.number
	}
	if a.node != b.node {
		return a.node < b.node
	}
	if a.kind == 0 {
		return a.number < b.number
	}
	return a.id < b.id
}
func boundedRolloverRecord(r wire.MetadataArchiveRecord) bool {
	if !validArchiveRecord(r) || r.Bytes > rolloverByteLimit {
		return false
	}
	var n int64
	for _, v := range r.Counts {
		n += v
	}
	return n <= rolloverRowLimit
}
func parseRolloverRows(ctx context.Context, binding string, r wire.MetadataArchiveRecord, read func(io.Writer) error) (rolloverRows, error) {
	var out rolloverRows
	if !boundedRolloverRecord(r) {
		return out, ErrHistoryRolloverPreview
	}
	p := &archiveLookupParser{ctx: ctx, binding: binding, record: r, key: archiveLookupKey{kind: 3}, historySink: out.collect}
	if e := read(p); e != nil {
		return rolloverRows{}, e
	}
	if _, e := p.finish(); e != nil {
		return rolloverRows{}, e
	}
	return out, nil
}

type rolloverBuffer struct{ bytes.Buffer }

func (b *rolloverBuffer) Write(p []byte) (int, error) {
	if int64(len(p)) > rolloverByteLimit-int64(b.Len()) {
		return 0, ErrHistoryRolloverPreview
	}
	return b.Buffer.Write(p)
}

// Strict ordered merge: every predecessor and delta row is emitted exactly
// once. Equal sort keys are conflicts, not updates. The production parser
// then validates cross-class joins and outbox's independent uniqueness key.
func mergeRollover(ctx context.Context, binding string, prior, delta rolloverRows, r *wire.MetadataArchiveRecord, dst io.Writer) (*receiptIndex, error) {
	if prior.size+delta.size > rolloverByteLimit || int64(len(prior.rows)+len(delta.rows)) > rolloverRowLimit {
		return nil, ErrHistoryRolloverPreview
	}
	var out rolloverBuffer
	enc := json.NewEncoder(&out)
	if e := enc.Encode(metadataLookupHeader{"aih-clipboard-metadata-archive/1", binding, r.Revision, r.CheckpointDigest}); e != nil {
		return nil, e
	}
	i, j := 0, 0
	for i < len(prior.rows) || j < len(delta.rows) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		var x rolloverRow
		if i == len(prior.rows) || (j < len(delta.rows) && rolloverLess(delta.rows[j], prior.rows[i])) {
			x = delta.rows[j]
			j++
		} else if j == len(delta.rows) || rolloverLess(prior.rows[i], delta.rows[j]) {
			x = prior.rows[i]
			i++
		} else {
			return nil, ErrHistoryIndex
		}
		if _, e := out.Write(x.raw); e != nil {
			return nil, e
		}
		if _, e := out.Write([]byte{'\n'}); e != nil {
			return nil, e
		}
		r.Counts[x.kind]++
	}
	r.Bytes = int64(out.Len())
	sum := sha256.Sum256(out.Bytes())
	r.Digest = hex.EncodeToString(sum[:])
	if !boundedRolloverRecord(*r) {
		return nil, ErrHistoryRolloverPreview
	}
	idx := &receiptIndex{entries: make(map[receiptIndexKey]receiptIndexEntry), digest: r.Digest}
	p := &archiveLookupParser{ctx: ctx, binding: binding, record: *r, key: archiveLookupKey{kind: 3}, historySink: idx.history.collect}
	p.receiptSink = func(sender, id string, digest []byte, expiry int64) error {
		var v receiptIndexEntry
		copy(v.digest[:], digest)
		v.expiry = expiry
		k := receiptIndexKey{sender, id}
		if _, hit := idx.entries[k]; hit {
			return ErrHistoryIndex
		}
		idx.entries[k] = v
		return nil
	}
	if _, e := p.Write(out.Bytes()); e != nil {
		return nil, e
	}
	if _, e := p.finish(); e != nil {
		return nil, e
	}
	idx.history.exchange = p.exchange
	if dst != nil {
		if _, e := dst.Write(out.Bytes()); e != nil {
			return nil, e
		}
	}
	return idx, nil
}

// Callers must own a verified private image or a precommitted exact
// protected-image transition, with the installation lease held.
func rolloverImageTx(ctx context.Context, dir string, f *os.File, work func(*sql.Tx) error) (err error) {
	path := filepath.Join(dir, "identity.db")
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if e = validateBackupHandle(backupFile{path, info}, f); e != nil {
		return e
	}
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "synchronous(EXTRA)")
	q.Add("_pragma", "secure_delete(ON)")
	q.Add("_pragma", "temp_store(MEMORY)")
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var journal string
	var sync, temp, secure int
	if e = tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&temp); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA secure_delete").Scan(&secure); e != nil {
		return e
	}
	if journal != "delete" || sync != 3 || temp != 2 || secure != 1 {
		return ErrHistoryRolloverPreview
	}
	pages, e := fencePageBudget(ctx, tx, compactionIdentityLimit, 0)
	if e != nil {
		return e
	}
	if e = setFencePageCap(ctx, tx, pages); e != nil {
		return e
	}
	if e = work(tx); e != nil {
		return e
	}
	return tx.Commit()
}
func classifyRollover(ctx context.Context, tx *sql.Tx, at time.Time) error {
	if e := classifyDispositionBatch(ctx, tx, &wire.DispositionArchiveResult{}, true, func() time.Time { return at }); e != nil {
		return e
	}
	before, e := exchangeArchiveSnapshot(ctx, tx)
	if e != nil {
		return e
	}
	if _, e = archiveExchangeBatch(ctx, tx, before, before.Candidates, exchangeArchiveCandidates); e != nil {
		return e
	}
	if _, e = confirmedArchiveSnapshot(ctx, tx); e != nil {
		return e
	}
	if e = classifyReceiptBatch(ctx, tx, &wire.ReceiptArchiveResult{}); e != nil {
		return e
	}
	return classifyOutboxBatch(ctx, tx, &wire.OutboxArchiveResult{})
}
func purgeRolloverDelta(ctx context.Context, tx *sql.Tx, counts [5]int64) error {
	for _, step := range []struct {
		kind int
		q    string
	}{
		{0, "DELETE FROM main.clipboard_inbox_disposition_archive"},
		{2, "DELETE FROM main.clipboard_confirmed_history WHERE EXISTS(SELECT 1 FROM main.clipboard_exchange_history h WHERE h.node_id=clipboard_confirmed_history.node_id AND h.exchange_id=clipboard_confirmed_history.exchange_id AND h.archived=1)"},
		{1, "DELETE FROM main.clipboard_exchange_history WHERE archived=1"},
		{3, "DELETE FROM main.clipboard_inbox_receipts WHERE archived=1 AND envelope IS NULL"},
		{4, "DELETE FROM main.clipboard_outbox WHERE archived=1 AND " + outboxArchiveTerminal},
	} {
		r, e := tx.ExecContext(ctx, step.q)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != counts[step.kind] {
			return ErrHistoryRolloverPreview
		}
	}
	return nil
}

// Preview only. No witness promotion, catalog registration, archive output,
// schema transition or source DB writes. A future apply must reproduce the
// exact plan and authorize publication independently.
func PreviewHistoryRollover(ctx context.Context, root, required, expected, replica string) (result wire.HistoryRolloverPreview, err error) {
	if !wire.ValidBackupDigest(expected) || !filepath.IsAbs(replica) {
		return result, ErrHistoryRolloverPreview
	}
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrHistoryRolloverPreview
		}
		fenced, proof, e := inspectFenceImage(ctx, source)
		if e != nil || !fenced {
			return ErrHistoryRolloverPreview
		}
		b, e := bindingFromImage(ctx, source)
		if e != nil || b == nil || !b.MigratedOutbox {
			return ErrHistoryRolloverPreview
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, b); e != nil {
			return e
		}
		record, e := findArchive(ctx, w.witnessOwner, b.Revision)
		if e != nil || record.Digest != b.Digest || !boundedRolloverRecord(record) {
			return ErrHistoryRolloverPreview
		}
		if w.record.Revision <= b.Revision || w.record.Revision >= rolloverRevisionLimit {
			return ErrHistoryRolloverPreview
		}
		cfg := ReceiptIndexConfig{Directory: b.Directory, Revision: b.Revision}
		idx, e := loadReceiptIndex(ctx, root, w.witnessOwner, cfg)
		if e != nil {
			return e
		}
		if !matchesReceiptBinding(b, &cfg, idx) {
			return ErrHistoryRolloverPreview
		}
		if e = idx.reconcile(ctx, source); e != nil {
			return e
		}
		pair, e := openMigrationReplicaPair(ctx, root, w.witnessOwner, *b, replica)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, pair.close()) }()
		if e = pair.verify(ctx); e != nil {
			return e
		}
		prior, e := parseRolloverRows(ctx, w.binding, record, func(dst io.Writer) error {
			x := pair.entries[0]
			return verifyArchiveHandle(ctx, x.dir, record, x.info, x.file, dst)
		})
		if e != nil {
			return e
		}
		at := time.Now().Truncate(time.Second)
		result = wire.HistoryRolloverPreview{CheckpointDigest: before.Digest, PriorRevision: b.Revision, PriorDigest: b.Digest, PriorCounts: record.Counts, ClassificationTime: at.Unix(), CandidateRevision: b.Revision, CandidateDigest: b.Digest, CandidateCounts: record.Counts, CandidateBytes: record.Bytes, SimulatedPurgeDigest: before.Digest}
		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			if e := rolloverImageTx(ctx, dir, f, func(tx *sql.Tx) error { return classifyRollover(ctx, tx, at) }); e != nil {
				return e
			}
			candidate := wire.MetadataArchiveRecord{Version: 1, Revision: w.record.Revision, CheckpointDigest: before.Digest, PublicationMode: metadataPublicationMode()}
			deltaRecord := candidate
			var deltaBytes rolloverBuffer
			if e := exportMetadataRows(ctx, f, w.binding, &deltaRecord, &deltaBytes); e != nil {
				return e
			}
			result.DeltaCounts = deltaRecord.Counts
			if deltaRecord.Counts == [5]int64{} {
				return nil
			}
			all, e := archiveCatalog(ctx, w.witnessOwner)
			if e != nil || len(all) >= metadataArchiveLimit {
				return ErrHistoryRolloverPreview
			}
			for _, r := range all {
				if r.Revision == candidate.Revision {
					return ErrHistoryRolloverPreview
				}
			}
			delta, e := parseRolloverRows(ctx, w.binding, deltaRecord, func(dst io.Writer) error { _, e := dst.Write(deltaBytes.Bytes()); return e })
			if e != nil {
				return e
			}
			merged, e := mergeRollover(ctx, w.binding, prior, delta, &candidate, nil)
			if e != nil {
				return e
			}
			if e = rolloverImageTx(ctx, dir, f, func(tx *sql.Tx) error { return purgeRolloverDelta(ctx, tx, deltaRecord.Counts) }); e != nil {
				return e
			}
			fenced, post, e := inspectFenceImage(ctx, f)
			if e != nil || !fenced || post != proof {
				return ErrHistoryRolloverPreview
			}
			actual, e := bindingFromImage(ctx, f)
			if e != nil || actual == nil || *actual != *b {
				return ErrHistoryRolloverPreview
			}
			if e = merged.reconcile(ctx, f); e != nil {
				return e
			}
			result.Changed = true
			result.CandidateRevision = candidate.Revision
			result.CandidateDigest = candidate.Digest
			result.CandidateBytes = candidate.Bytes
			result.CandidateCounts = candidate.Counts
			return nil
		})
		if e != nil {
			return e
		}
		if after.IdentityBytes > compactionIdentityLimit || after.IdentityBytes+after.MailboxBytes > compactionCombinedLimit || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrHistoryRolloverPreview
		}
		if result.Changed {
			result.SimulatedPurgeDigest = after.Digest
		} else if after != before {
			return ErrHistoryRolloverPreview
		}
		if e = pair.verify(ctx); e != nil {
			return e
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before || time.Now().Unix() < at.Unix() {
			return ErrHistoryRolloverPreview
		}
		return nil
	})
	if err != nil {
		result = wire.HistoryRolloverPreview{}
	}
	return result, err
}

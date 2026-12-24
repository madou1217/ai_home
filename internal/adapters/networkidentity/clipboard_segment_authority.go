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
	"strings"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const segmentAuthorityHeadTable = "witness_segment_authority"
const segmentAuthorityHeadSchema = `CREATE TABLE witness_segment_authority (
 id INTEGER PRIMARY KEY CHECK(id=1),
 record BLOB NOT NULL CHECK(typeof(record)='blob' AND length(record)<=32768)
 )`
const segmentAuthorityTransitionTable = "witness_segment_authority_transition"
const segmentAuthorityTransitionSchema = `CREATE TABLE IF NOT EXISTS witness_segment_authority_transition (
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>1),
 before_digest TEXT NOT NULL,
 after_digest TEXT NOT NULL
 )`

var ErrSegmentAuthorityUncertain = errors.New("clipboard_segment_authority_outcome_uncertain: inspect witness state; recover only a running authority transition")
var ErrSegmentAuthorityCommitted = errors.New("clipboard_segment_authority_committed_with_cleanup_error: inspect clean witness and schema-fence-status; do not retry or recover blindly")

// The first durable authority is a single complete, already certified
// baseline. A bounded canonical append log extends that baseline.
type segmentAuthorityHead struct {
	Revision      int64  `json:"revision,string"`
	ArchiveDigest string `json:"archiveDigest"`
	ChainDigest   string `json:"chainDigest"`
	OldDirectory  string `json:"oldDirectory"`
	OldReplica    string `json:"oldReplica"`
	Primary       string `json:"primary"`
	Replica       string `json:"replica"`
	AppendLog     string `json:"appendLog,omitempty"`
	RepackFrom    string `json:"repackFrom,omitempty"`
	RepackBase    string `json:"repackBase,omitempty"`
}

func (h segmentAuthorityHead) old() wire.ReceiptIndexBinding {
	return wire.ReceiptIndexBinding{FullHistory: true, RolledHistory: true, MigratedReceipts: true, MigratedDispositions: true, MigratedExchanges: true, MigratedOutbox: true, Directory: h.OldDirectory, Revision: h.Revision, Digest: h.ArchiveDigest}
}
func (h segmentAuthorityHead) target() wire.ReceiptIndexBinding {
	b := h.old()
	b.SegmentedHistory = true
	b.Directory = h.Primary
	b.Digest = h.ChainDigest
	if h.AppendLog != "" {
		g, e := h.generations()
		if e != nil {
			return wire.ReceiptIndexBinding{}
		}
		last := g[len(g)-1]
		b.Revision = last.Source.Revision
		b.Digest = last.Digest
	}
	return b
}
func (h segmentAuthorityHead) valid() bool {
	if !wire.ValidBackupDigest(h.ArchiveDigest) || !wire.ValidBackupDigest(h.ChainDigest) || h.ArchiveDigest == h.ChainDigest {
		return false
	}
	paths := []string{h.OldDirectory, h.OldReplica, h.Primary, h.Replica}
	for i, p := range paths {
		if !(ReceiptIndexConfig{Directory: p, Revision: h.Revision}).Valid() {
			return false
		}
		for _, prev := range paths[:i] {
			if p == prev {
				return false
			}
		}
	}
	if h.RepackBase != "" || h.RepackFrom != "" {
		if _, e := h.repackRecord(); e != nil {
			return false
		}
	}
	if _, e := h.generations(); e != nil {
		return false
	}
	return true
}
func readSegmentAuthorityHead(ctx context.Context, q schemaFenceQueryer) (result *segmentAuthorityHead, err error) {
	rows, e := q.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN length(sql)<=2048 THEN sql ELSE '' END FROM main.sqlite_schema WHERE lower(name)=? OR lower(tbl_name)=? LIMIT 2`, segmentAuthorityHeadTable, segmentAuthorityHeadTable)
	if e != nil {
		return nil, e
	}
	schemaRows := rows
	defer func() {
		err = errors.Join(err, schemaRows.Close())
		if err != nil {
			result = nil
		}
	}()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var typ, name, target, ddl string
	if e = rows.Scan(&typ, &name, &target, &ddl); e != nil {
		return nil, e
	}
	if typ != "table" || name != segmentAuthorityHeadTable || target != name || ddl != segmentAuthorityHeadSchema || rows.Next() {
		return nil, ErrHistorySegments
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if e = rows.Close(); e != nil {
		return nil, e
	}
	rows, e = q.QueryContext(ctx, `SELECT CASE WHEN typeof(id)='integer' THEN id ELSE 0 END,CASE WHEN typeof(record)='blob' AND length(record)<=32768 THEN record ELSE NULL END FROM main.witness_segment_authority LIMIT 2`)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, rows.Close())
		if err != nil {
			result = nil
		}
	}()
	if !rows.Next() {
		return nil, ErrHistorySegments
	}
	var id int
	var raw []byte
	var h segmentAuthorityHead
	if e = rows.Scan(&id, &raw); e != nil {
		return nil, e
	}
	if id != 1 || json.Unmarshal(raw, &h) != nil || !h.valid() || rows.Next() {
		return nil, ErrHistorySegments
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	canonical, e := json.Marshal(h)
	if e != nil || !bytes.Equal(raw, canonical) {
		return nil, ErrHistorySegments
	}
	if e = rows.Close(); e != nil {
		return nil, e
	}
	return &h, nil
}

// A baseline's complete typed index is loaded via the same canonical parser
// as the legacy runtime, not historical row-digest lookups. This preserves
// all existing replay, cursor, outbox pagination and reconciliation semantics.
type segmentAuthorityPair struct {
	dirs            [2]*archiveDirectory
	record          wire.MetadataArchiveRecord
	pinned          [2][]authorityMember
	children        map[int64]*segmentAuthorityPair
	verifiedMembers [2]int
}

func openSegmentAuthorityPair(ctx context.Context, root string, w *witnessOwner, h segmentAuthorityHead) (result *segmentAuthorityPair, err error) {
	if !h.valid() {
		return nil, ErrHistorySegments
	}
	var ddl string
	if e := w.db.QueryRowContext(ctx, "SELECT CASE WHEN length(sql)<=1024 THEN sql ELSE '' END FROM main.sqlite_schema WHERE name='metadata_archive_catalog' AND type='table'").Scan(&ddl); e != nil {
		return nil, e
	}
	want := strings.TrimSuffix(strings.TrimSpace(strings.Replace(metadataArchiveSchema, "CREATE TABLE IF NOT EXISTS ", "CREATE TABLE ", 1)), ";")
	if ddl != want {
		return nil, ErrHistorySegments
	}
	var r wire.MetadataArchiveRecord
	var e error
	if h.RepackBase != "" {
		r, e = h.repackRecord()
	} else {
		r, e = findArchive(ctx, w, h.Revision)
	}
	if e != nil || r.Digest != h.ArchiveDigest || !boundedRolloverRecord(r) {
		return nil, ErrHistorySegments
	}
	p := &segmentAuthorityPair{record: r}
	defer func() {
		if result == nil {
			err = errors.Join(err, p.close())
		}
	}()
	for i, path := range []string{h.Primary, h.Replica} {
		p.dirs[i], e = openArchiveDirectory(root, w.path, path)
		if e != nil {
			return nil, e
		}
	}
	if e = independentSegmentDirs(p.dirs[0], p.dirs[1]); e != nil {
		return nil, e
	}
	return p, nil
}
func (p *segmentAuthorityPair) close() (err error) {
	for _, child := range p.children {
		err = errors.Join(err, child.closeMembers())
	}
	err = errors.Join(err, p.closeMembers())
	for i := len(p.dirs) - 1; i >= 0; i-- {
		if p.dirs[i] != nil {
			err = errors.Join(err, p.dirs[i].lease.Close())
		}
	}
	return err
}

type authorityMember struct {
	path string
	info os.FileInfo
	file *os.File
}

func pinAuthorityMember(path string) (result authorityMember, err error) {
	i, e := os.Lstat(path)
	if e != nil {
		return result, e
	}
	f, e := openArchiveSyncHandle(path)
	if e != nil {
		return result, e
	}
	defer func() {
		if result.file == nil {
			err = errors.Join(err, f.Close())
		}
	}()
	if e = validateBackupHandle(backupFile{path, i}, f); e != nil {
		return result, e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return result, e
	}
	return authorityMember{path, i, f}, nil
}
func (m authorityMember) verify(ctx context.Context, d *archiveDirectory) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := validateBackupHandle(backupFile{m.path, m.info}, m.file); e != nil {
		return e
	}
	if e := validateArchiveFileHandle(m.file); e != nil {
		return e
	}
	current, e := os.Lstat(m.path)
	if e != nil || !sameBackupFile(m.info, current) {
		return ErrHistorySegments
	}
	return d.validate()
}
func (p *segmentAuthorityPair) syncMembers(ctx context.Context, i int, m wire.HistorySegmentManifest) error {
	d := p.dirs[i]
	paths := make([]string, 0, len(m.Segments)+1)
	for _, part := range m.Segments {
		paths = append(paths, segmentFilename(d, p.record.Revision, part.Ordinal))
	}
	paths = append(paths, segmentManifestFilename(d, p.record.Revision))
	if len(paths) > 64 {
		return ErrHistorySegments
	}
	if p.pinned[i] == nil {
		for _, path := range paths {
			member, e := pinAuthorityMember(path)
			if e != nil {
				return e
			}
			p.pinned[i] = append(p.pinned[i], member)
		}
	}
	if len(paths) != len(p.pinned[i]) {
		return ErrHistorySegments
	}
	for j, member := range p.pinned[i] {
		if member.path != paths[j] {
			return ErrHistorySegments
		}
		if e := member.verify(ctx, d); e != nil {
			return e
		}
		if e := member.file.Sync(); e != nil {
			return e
		}
		if e := member.verify(ctx, d); e != nil {
			return e
		}
	}
	if e := syncWitnessDirectory(d.path); e != nil {
		return e
	}
	return syncMigrationParents(ctx, d.path)
}

// Read the very descriptors synced by syncMembers. The pathname lookup
// is only a selector for the bounded, already pinned set, never a reopen.
func (p *segmentAuthorityPair) readPinned(i int) segmentMemberReader {
	return func(ctx context.Context, d *archiveDirectory, path string, limit int64) ([]byte, error) {
		if d != p.dirs[i] {
			return nil, ErrHistorySegments
		}
		for _, m := range p.pinned[i] {
			if m.path != path {
				continue
			}
			if m.info.Size() <= 0 || m.info.Size() > limit {
				return nil, ErrHistorySegments
			}
			if e := m.verify(ctx, d); e != nil {
				return nil, e
			}
			b, e := io.ReadAll(io.NewSectionReader(m.file, 0, limit+1))
			if e != nil {
				return nil, e
			}
			if int64(len(b)) != m.info.Size() || int64(len(b)) > limit {
				return nil, ErrHistorySegments
			}
			if e = m.verify(ctx, d); e != nil {
				return nil, e
			}
			return b, ctx.Err()
		}
		return nil, ErrHistorySegments
	}
}
func (p *segmentAuthorityPair) loadGeneration(ctx context.Context, w *witnessOwner, expected string, previous string, durable bool, maxPins [2]int) (*receiptIndex, wire.HistorySegmentGeneration, error) {
	return p.loadGenerationRows(ctx, w, expected, previous, durable, maxPins, nil)
}
func (p *segmentAuthorityPair) loadGenerationRows(ctx context.Context, w *witnessOwner, expected, previous string, durable bool, maxPins [2]int, sink func(int, []any, []byte) error) (*receiptIndex, wire.HistorySegmentGeneration, error) {
	return p.loadGenerationWithSink(ctx, w, expected, previous, durable, maxPins, "", sink)
}

// A nonempty scratchRoot keeps parser joins and uniqueness checks on private
// disposable disk indexes. The legacy typed-map callers remain unchanged.
// Nothing produced by sink is admitted until both replicas and commitments pass.
func (p *segmentAuthorityPair) loadGenerationWithSink(ctx context.Context, w *witnessOwner, expected, previous string, durable bool, maxPins [2]int, scratchRoot string, sink func(int, []any, []byte) error) (idx *receiptIndex, generation wire.HistorySegmentGeneration, err error) {
	r := p.record
	idx = &receiptIndex{digest: expected}
	if scratchRoot == "" {
		idx.entries = make(map[receiptIndexKey]receiptIndexEntry)
	}
	var scratch [2]*segmentDiskIndex
	defer func() {
		for _, disk := range scratch {
			if disk != nil {
				err = errors.Join(err, disk.file.Close())
			}
		}
		err = errors.Join(err, ctx.Err())
		if err != nil {
			idx = nil
			generation = wire.HistorySegmentGeneration{}
		}
	}()
	var first []byte
	for i, d := range p.dirs {
		delta := newSegmentChainDelta(nil, [5]int64{}, 0)
		parser := &archiveLookupParser{ctx: ctx, binding: w.binding, record: r, key: archiveLookupKey{kind: 3}, rowSink: delta.row}
		if scratchRoot != "" {
			var e error
			scratch[i], e = newSegmentDiskIndex(ctx, scratchRoot, r)
			if e != nil {
				return nil, wire.HistorySegmentGeneration{}, e
			}
			parser.diskIndex = scratch[i]
		}
		if i == 0 {
			if sink != nil {
				parser.rowSink = func(kind int, v []any, raw []byte) error {
					if e := delta.row(kind, v, raw); e != nil {
						return e
					}
					return sink(kind, v, raw)
				}
			}
			if scratchRoot == "" {
				parser.historySink = idx.history.collect
				parser.receiptSink = func(sender, id string, digest []byte, expiry int64) error {
					k := receiptIndexKey{sender, id}
					if _, found := idx.entries[k]; found {
						return ErrHistorySegments
					}
					var v receiptIndexEntry
					copy(v.digest[:], digest)
					v.expiry = expiry
					idx.entries[k] = v
					return nil
				}
			}
		}
		reader := segmentMemberReader(readSegmentMember)
		if durable {
			// First discover the bounded canonical set, then pin and sync it.
			// The authoritative parser below sees only these same descriptors.
			raw, e := readSegmentMember(ctx, d, segmentManifestFilename(d, r.Revision), segmentManifestLimit)
			if e != nil {
				return nil, wire.HistorySegmentGeneration{}, e
			}
			var proposed wire.HistorySegmentManifest
			if json.Unmarshal(raw, &proposed) != nil {
				return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
			}
			if e = validateSegmentManifest(proposed, r); e != nil {
				return nil, wire.HistorySegmentGeneration{}, e
			}
			canonical, e := encodeSegmentManifest(proposed)
			if e != nil || !bytes.Equal(raw, canonical) {
				return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
			}
			if len(proposed.Segments)+1 > maxPins[i] {
				return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
			}
			if e = p.syncMembers(ctx, i, proposed); e != nil {
				return nil, wire.HistorySegmentGeneration{}, e
			}
			reader = p.readPinned(i)
		}
		m, e := verifyHistorySegmentsUsingReader(ctx, d, w.binding, r, parser, reader)
		if e != nil {
			return nil, wire.HistorySegmentGeneration{}, e
		}
		if e = delta.finish(r); e != nil {
			return nil, wire.HistorySegmentGeneration{}, e
		}
		raw, e := encodeSegmentManifest(m)
		if e != nil {
			return nil, wire.HistorySegmentGeneration{}, e
		}
		if i == 0 {
			first = raw
			if scratchRoot == "" {
				idx.history.exchange = parser.exchange
			}
		} else if !bytes.Equal(first, raw) {
			return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
		}
		sum := sha256.Sum256(raw)
		g := wire.HistorySegmentGeneration{Source: r, ManifestDigest: hex.EncodeToString(sum[:]), PreviousDigest: previous, DeltaCounts: delta.added, DeltaBytes: delta.bytes, DeltaDigest: hex.EncodeToString(delta.hash.Sum(nil))}
		digest, e := segmentChainCommitment(w.binding, g)
		if previous != strings.Repeat("0", 64) {
			digest, e = segmentAppendCommitment(w.binding, g)
		}
		if e != nil || digest != expected {
			return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
		}
		g.Digest = digest
		generation = g
		p.verifiedMembers[i] = len(m.Segments) + 1
		if durable {
			if len(p.pinned[i]) != len(m.Segments)+1 {
				return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
			}
			for _, member := range p.pinned[i] {
				if e = member.verify(ctx, d); e != nil {
					return nil, wire.HistorySegmentGeneration{}, e
				}
			}
		}
	}
	if scratchRoot == "" && int64(len(idx.entries)) != r.Counts[3] {
		return nil, wire.HistorySegmentGeneration{}, ErrHistorySegments
	}
	if e := ctx.Err(); e != nil {
		return nil, wire.HistorySegmentGeneration{}, e
	}
	return idx, generation, nil
}
func (p *segmentAuthorityPair) validatePinned(ctx context.Context) error {
	for _, child := range p.children {
		if e := child.validatePinned(ctx); e != nil {
			return e
		}
	}
	for i, d := range p.dirs {
		if len(p.pinned[i]) == 0 {
			return ErrHistorySegments
		}
		for _, m := range p.pinned[i] {
			if e := m.verify(ctx, d); e != nil {
				return e
			}
		}
	}
	return ctx.Err()
}
func loadSegmentAuthorityRuntime(ctx context.Context, root string, w *witnessOwner, b wire.ReceiptIndexBinding, cfg ReceiptIndexConfig) (idx *receiptIndex, err error) {
	h, e := readSegmentAuthorityHead(ctx, w.db)
	if e != nil || h == nil || h.target() != b || cfg.Directory != b.Directory || cfg.Revision != b.Revision || w.record.State != "clean" || b.Revision >= w.record.Revision {
		return nil, ErrHistorySegments
	}
	pair, e := openSegmentAuthorityPair(ctx, root, w, *h)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, pair.close())
		if err != nil {
			err = errors.Join(err, idx.closeRuntimeDisk())
			idx = nil
		}
	}()
	return pair.loadRuntimeRuns(ctx, root, w, *h, false)
}
func writeSegmentAuthority(ctx context.Context, dir string, source *os.File, proof fenceIdentityProof, h segmentAuthorityHead) error {
	return rolloverImageTx(ctx, dir, source, func(tx *sql.Tx) error {
		fenced, p, e := verifyFenceTarget(ctx, tx)
		if e != nil || !fenced || p != proof {
			return ErrHistorySegments
		}
		old, e := readReceiptBinding(ctx, tx)
		if e != nil || old == nil || *old != h.old() {
			return ErrHistorySegments
		}
		target := h.target()
		res, e := tx.ExecContext(ctx, "UPDATE main.clipboard_receipt_index_binding SET directory=?,digest=? WHERE id=1 AND directory=? AND revision=? AND digest=?", target.Directory, target.Digest, old.Directory, old.Revision, old.Digest)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil || n != 1 {
			return ErrHistorySegments
		}
		if _, e = tx.ExecContext(ctx, "DROP INDEX main.device_identity"); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, segmentedHistoryFenceIndexSQL); e != nil {
			return e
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
func verifySegmentAuthorityImage(ctx context.Context, source *os.File, h segmentAuthorityHead, post bool, idx *receiptIndex) error {
	b, e := bindingFromImage(ctx, source)
	expected := h.old()
	if post {
		expected = h.target()
	}
	if e != nil || b == nil || *b != expected {
		return ErrHistorySegments
	}
	return idx.reconcile(ctx, source)
}
func (w *witnessOwner) beginSegmentAuthority(ctx context.Context, h segmentAuthorityHead, after string) error {
	if w.record.State != "clean" || w.record.Revision >= rolloverRevisionLimit || !h.valid() || !wire.ValidBackupDigest(after) || after == w.record.Digest {
		return ErrHistorySegments
	}
	if e := w.validate(); e != nil {
		return e
	}
	raw, e := json.Marshal(h)
	if e != nil || len(raw) > 32768 {
		return ErrHistorySegments
	}
	tx, e := w.db.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = verifyDurableSQLite(ctx, tx); e != nil {
		return e
	}
	fenced, e := receiptPublicationFenced(ctx, tx)
	if e != nil || !fenced {
		return ErrHistorySegments
	}
	previous, e := readSegmentAuthorityHead(ctx, tx)
	if e != nil {
		return e
	}
	if previous == nil {
		if h.AppendLog != "" {
			return ErrHistorySegments
		}
		if _, e = tx.ExecContext(ctx, segmentAuthorityHeadSchema); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO main.witness_segment_authority(id,record) VALUES(1,?)", raw); e != nil {
			return e
		}
	} else {
		prior, e := h.previous()
		if e != nil || prior != *previous || !h.pendingAppend(w.record.Revision, w.record.Digest) {
			return ErrHistorySegments
		}
		if e = replaceSegmentHead(ctx, tx, *previous, h); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, segmentAuthorityTransitionSchema); e != nil {
		return e
	}
	if e = w.updateRecordTx(ctx, tx, "running", w.record.Digest); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO main."+segmentAuthorityTransitionTable+"(id,binding,revision,before_digest,after_digest) VALUES(1,?,?,?,?)", w.binding, w.record.Revision+1, w.record.Digest, after); e != nil {
		return e
	}
	if _, e = fencePageBudget(ctx, tx, schemaFenceWitnessLimit, 0); e != nil {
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
func (w *witnessOwner) finishSegmentAuthority(ctx context.Context, h segmentAuthorityHead, digest, after string) error {
	if e := rejectRepackMarker(ctx, w.db); e != nil {
		return e
	}

	if w.record.Revision == 1<<63-1 || !wire.ValidBackupDigest(after) || (digest != w.record.Digest && digest != after) || (h.AppendLog != "" && !h.pendingAppend(w.record.Revision-1, w.record.Digest)) {
		return ErrHistorySegments
	}
	e := w.runtimeTx(context.WithoutCancel(ctx), func(tx *sql.Tx, args []any) error {
		if e := rejectRepackMarker(ctx, tx); e != nil {
			return e
		}
		present, e := receiptPublicationFenced(ctx, tx)
		if e != nil || !present {
			return ErrHistorySegments
		}
		actual, e := readSegmentAuthorityHead(ctx, tx)
		if e != nil || actual == nil || *actual != h {
			return ErrHistorySegments
		}
		r, e := tx.ExecContext(ctx, "DELETE FROM main."+segmentAuthorityTransitionTable+" WHERE id=1 AND binding=? AND revision=? AND before_digest=? AND after_digest=?", append(args, after)...)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return ErrHistorySegments
		}
		if _, e = tx.ExecContext(ctx, "DROP TABLE main."+segmentAuthorityTransitionTable); e != nil {
			return e
		}
		if digest != after {
			if h.AppendLog == "" {
				if _, e = tx.ExecContext(ctx, "DROP TABLE main."+segmentAuthorityHeadTable); e != nil {
					return e
				}
			} else {
				prior, e := h.previous()
				if e != nil {
					return e
				}
				if e = replaceSegmentHead(ctx, tx, h, prior); e != nil {
					return e
				}
			}
		}
		return w.updateRecordTx(ctx, tx, "clean", digest)
	})
	if e == nil {
		w.record = wire.BackupWitnessStatus{Revision: w.record.Revision + 1, State: "clean", Digest: digest}
	}
	return e
}
func authorityPairs(ctx context.Context, root string, w *witnessOwner, h segmentAuthorityHead) (old *migrationArchivePair, next *segmentAuthorityPair, err error) {
	old, e := openMigrationReplicaPair(ctx, root, w, h.old(), h.OldReplica)
	if e != nil {
		return nil, nil, e
	}
	oldOwner := old
	var nextOwner *segmentAuthorityPair
	success := false
	defer func() {
		if !success {
			err = errors.Join(err, oldOwner.close())
			if nextOwner != nil {
				err = errors.Join(err, nextOwner.close())
			}
		}
	}()
	next, e = openSegmentAuthorityPair(ctx, root, w, h)
	if e != nil {
		return nil, nil, e
	}
	nextOwner = next
	for _, d := range next.dirs {
		for _, p := range old.entries {
			if e = independentSegmentDirs(d, p.dir); e != nil {
				return nil, nil, e
			}
		}
	}
	if e = independentSegmentDirs(old.entries[0].dir, old.entries[1].dir); e != nil {
		return nil, nil, e
	}
	success = true
	return old, next, nil
}
func ApplySegmentAuthority(ctx context.Context, root, required, expected, approved, oldReplica, primary, replica string) (result wire.IdentitySchemaFenceStatus, err error) {
	if !wire.ValidBackupDigest(expected) || !wire.ValidBackupDigest(approved) {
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
		if e != nil || b == nil || !b.RolledHistory || b.SegmentedHistory {
			return ErrHistorySegments
		}
		if e = checkReceiptPublicationPolicy(ctx, w.witnessOwner, b); e != nil {
			return e
		}
		h := segmentAuthorityHead{Revision: b.Revision, ArchiveDigest: b.Digest, ChainDigest: approved, OldDirectory: b.Directory, OldReplica: oldReplica, Primary: primary, Replica: replica}
		if !h.valid() || h.old() != *b {
			return ErrHistorySegments
		}
		fenced, proof, e := inspectFenceImage(ctx, source)
		if e != nil || !fenced {
			return ErrHistorySegments
		}
		old, next, e := authorityPairs(ctx, root, w.witnessOwner, h)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, old.close(), next.close()) }()
		if e = old.verify(ctx); e != nil {
			return e
		}
		idx, e := next.load(ctx, w.witnessOwner, h, true)
		if e != nil {
			return e
		}
		if e = verifySegmentAuthorityImage(ctx, source, h, false, idx); e != nil {
			return e
		}
		after, e := predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
			if e := writeSegmentAuthority(ctx, dir, f, proof, h); e != nil {
				return e
			}
			return verifySegmentAuthorityImage(ctx, f, h, true, idx)
		})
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
		if e = old.verify(ctx); e != nil {
			return e
		}
		if _, e = next.load(ctx, w.witnessOwner, h, true); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = w.validatePolicy(root); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		started = true
		if e = w.beginSegmentAuthority(ctx, h, after.Digest); e != nil {
			return e
		}
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = old.verify(ctx); e != nil {
			return e
		}
		if _, e = next.load(ctx, w.witnessOwner, h, true); e != nil {
			return e
		}
		if e = writeSegmentAuthority(ctx, root, source, proof, h); e != nil {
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
		if e = verifySegmentAuthorityImage(finish, source, h, true, idx); e != nil {
			return e
		}
		if e = old.verify(finish); e != nil {
			return e
		}
		if _, e = next.load(finish, w.witnessOwner, h, true); e != nil {
			return e
		}
		checked, e = compactionCheckpoint(finish, root, info, lease, source)
		if e != nil || checked != after {
			return ErrHistorySegments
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
		if e = finish.Err(); e != nil {
			return e
		}
		if e = old.verify(finish); e != nil {
			return e
		}
		if _, e = next.load(finish, w.witnessOwner, h, true); e != nil {
			return e
		}
		if e = next.validatePinned(finish); e != nil {
			return e
		}
		if e = w.finishSegmentAuthority(finish, h, after.Digest, after.Digest); e != nil {
			return e
		}
		committed = true
		if e = syncWitnessDirectory(w.path); e != nil {
			return e
		}
		target := h.target()
		result = wire.IdentitySchemaFenceStatus{Version: 10, Fenced: true, Changed: true, Revision: w.record.Revision, CheckpointDigest: after.Digest, ReceiptIndexBinding: &target}
		return nil
	})
	return result, err
}
func RecoverSegmentAuthority(ctx context.Context, root, required string, revision int64) (result wire.IdentityCompactionResult, err error) {
	return recoverSegmentAuthorityMode(ctx, root, required, revision, false)
}
func RecoverSegmentRepack(ctx context.Context, root, required string, revision int64) (wire.IdentityCompactionResult, error) {
	return recoverSegmentAuthorityMode(ctx, root, required, revision, true)
}
func recoverSegmentAuthorityMode(ctx context.Context, root, required string, revision int64, repack bool) (result wire.IdentityCompactionResult, err error) {

	started, committed := false, false
	defer func() {
		if err != nil {
			result = wire.IdentityCompactionResult{}
			if committed {
				err = errors.Join(ErrSegmentAuthorityCommitted, err)
			} else if started {
				err = errors.Join(ErrSegmentAuthorityUncertain, err)
			}
		}
	}()
	if revision <= 1 || revision == 1<<63-1 || !filepath.IsAbs(required) {
		return result, ErrHistorySegments
	}
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil || path != required {
		return result, ErrHistorySegments
	}
	w, e := openFenceWitnessState(ctx, root, path, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if w.record.Revision != revision {
		return result, ErrHistorySegments
	}
	if !repack {
		if e := rejectRepackMarker(ctx, w.db); e != nil {
			return result, e
		}
	}
	after, e := readExactTransition(ctx, w.witnessOwner, segmentAuthorityTransitionTable)
	if e != nil {
		return result, e
	}
	h, e := readSegmentAuthorityHead(ctx, w.db)
	if e != nil || h == nil {
		return result, ErrHistorySegments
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
		return result, ErrHistorySegments
	}
	if repack {
		return recoverSegmentRepack(ctx, root, info, lease, w, source, *h, snap, after, &started, &committed)
	}
	if h.AppendLog != "" {
		return recoverSegmentAppend(ctx, root, info, lease, w, source, *h, snap, after, &started, &committed)
	}
	old, next, e := authorityPairs(ctx, root, w.witnessOwner, *h)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, old.close(), next.close()) }()
	if e = old.verify(ctx); e != nil {
		return result, e
	}
	idx, e := next.load(ctx, w.witnessOwner, *h, true)
	if e != nil {
		return result, e
	}
	if e = verifySegmentAuthorityImage(ctx, source, *h, snap.Digest == after, idx); e != nil {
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
	if e = old.verify(ctx); e != nil {
		return result, e
	}
	if _, e = next.load(ctx, w.witnessOwner, *h, true); e != nil {
		return result, e
	}
	checked, e := compactionCheckpoint(ctx, root, info, lease, source)
	if e != nil || checked != snap {
		return result, ErrHistorySegments
	}
	if e = w.validatePolicy(root); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	started = true
	if e = next.validatePinned(ctx); e != nil {
		return result, e
	}
	if e = w.finishSegmentAuthority(ctx, *h, snap.Digest, after); e != nil {
		return result, e
	}
	committed = true
	if e = syncWitnessDirectory(w.path); e != nil {
		return result, e
	}
	return wire.IdentityCompactionResult{Changed: snap.Digest == after, Revision: w.record.Revision, CheckpointDigest: snap.Digest, IdentityBytes: snap.IdentityBytes}, nil
}

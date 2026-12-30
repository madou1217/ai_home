package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// ClipboardHierarchicalIndexAudit is an offline verification receipt, not a
// new root, transition approval, reusable cache or on-disk format selector.
// It proves a locator bijection for ONE independently catalogued archive's
// two copies. Cross-generation membership, live source reconciliation and
// F0-F5 authority admission remain separate and are deliberately not claimed.
type ClipboardHierarchicalIndexAudit struct {
	Format             string   `json:"format"`
	Revision           int64    `json:"revision"`
	ArchiveDigest      string   `json:"archiveDigest"`
	ManifestDigest     string   `json:"manifestDigest"`
	Counts             [5]int64 `json:"counts"`
	IndexRecords       [7]int64 `json:"indexRecords"`
	Shards             int64    `json:"shards"`
	DirectoryPages     int64    `json:"directoryPages"`
	DerivedBytes       int64    `json:"derivedBytes"`
	Copies             int      `json:"copies"`
	Complete           bool     `json:"complete"`
	AuthorityAdmission bool     `json:"authorityAdmission"`
}

// Read-only variant of the existing authority member pin. No fsync, source
// writer, witness transition or directory publication is performed here.
func pinHierarchicalAuditMembers(ctx context.Context, p *segmentAuthorityPair, i int) (wire.HistorySegmentManifest, error) {
	d := p.dirs[i]
	path := segmentManifestFilename(d, p.record.Revision)
	raw, e := readSegmentMember(ctx, d, path, segmentManifestLimit)
	if e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	var m wire.HistorySegmentManifest
	if json.Unmarshal(raw, &m) != nil || validateSegmentManifest(m, p.record) != nil {
		return m, ErrHistorySegments
	}
	canon, e := encodeSegmentManifest(m)
	if e != nil || !bytes.Equal(raw, canon) {
		return m, ErrHistorySegments
	}
	// Preserve the existing fixed-member authority FD bound; never silently
	// expand it for a metadata-only audit or a malformed manifest.
	if len(m.Segments)+1 > 64 {
		return m, ErrClipboardHierarchicalLimit
	}
	paths := make([]string, 0, len(m.Segments)+1)
	for _, part := range m.Segments {
		paths = append(paths, segmentFilename(d, p.record.Revision, part.Ordinal))
	}
	paths = append(paths, path)
	for _, name := range paths {
		if e = ctx.Err(); e != nil {
			return m, e
		}
		info, e := os.Lstat(name)
		if e != nil {
			return m, e
		}
		f, e := openPrivateMetadataRead(name, info)
		if e != nil {
			return m, e
		}
		member := authorityMember{name, info, f}
		p.pinned[i] = append(p.pinned[i], member)
		if e = member.verify(ctx, d); e != nil {
			return m, e
		}
	}
	pinned, e := p.readPinned(i)(ctx, d, path, segmentManifestLimit)
	if e != nil || !bytes.Equal(raw, pinned) {
		return m, errors.Join(ErrHistorySegments, e)
	}
	return m, nil
}

func buildHierarchicalLocatorRun(ctx context.Context, p *segmentAuthorityPair, i int, binding string) (result *runtimeHistoryDisk, manifest wire.HistorySegmentManifest, err error) {
	d := p.dirs[i]
	builder := hierarchicalIndexBuilder{sort: streamingGeneration{ctx: ctx, root: d.path}}
	defer func() {
		err = errors.Join(err, builder.sort.close(), ctx.Err())
		if err != nil {
			if result != nil {
				err = errors.Join(err, result.close())
				result = nil
			}
			manifest = wire.HistorySegmentManifest{}
		}
	}()
	idx, e := newSegmentDiskIndex(ctx, d.path, p.record)
	if e != nil {
		return nil, manifest, e
	}
	defer func() { err = errors.Join(err, idx.file.Close()) }()
	parser := &archiveLookupParser{ctx: ctx, binding: binding, record: p.record, key: archiveLookupKey{kind: 3}, diskIndex: idx, rowSink: builder.add}
	read := p.readPinned(i)
	ordinal := 0
	reader := func(ctx context.Context, d *archiveDirectory, path string, limit int64) ([]byte, error) {
		raw, e := read(ctx, d, path, limit)
		if e != nil {
			return nil, e
		}
		if path != segmentManifestFilename(d, p.record.Revision) {
			ordinal++
			if path != segmentFilename(d, p.record.Revision, ordinal) {
				return nil, ErrHistorySegments
			}
			if e = builder.beginPart(ordinal, raw); e != nil {
				return nil, e
			}
		}
		return raw, nil
	}
	manifest, err = verifyHistorySegmentsUsingReader(ctx, d, binding, p.record, parser, reader)
	if err != nil {
		return nil, manifest, err
	}
	result, err = builder.finish()
	return result, manifest, err
}

func compareHierarchicalAuditObjects(ctx context.Context, binding string, roots [7]ClipboardHierarchicalRef, objects *hierarchicalAuditObjects, expected *runtimeHistoryDisk, report *ClipboardHierarchicalIndexAudit) error {
	var position int64
	for laneID, lane := range clipboardHierarchicalLanes {
		budget := ClipboardHierarchicalBudget{MaxPages: 1, MaxBytes: clipboardHierarchicalPageBytes, MaxLeaves: clipboardHierarchicalFanout}
		it, e := NewClipboardHierarchicalIterator(ctx, objects.open, roots[laneID], binding, lane, budget)
		if e != nil {
			return e
		}
		for {
			leaf, e := it.Next()
			if e == io.EOF {
				if !it.Stats().Complete {
					return ErrClipboardHierarchicalIntegrity
				}
				break
			}
			if e != nil {
				return e
			}
			raw, e := objects.read(ctx, leaf.Reference)
			if e != nil {
				return e
			}
			e = ScanClipboardHierarchicalShard(ctx, raw, leaf.Reference, binding, lane, leaf.Lower, leaf.Upper, func(entry ClipboardHierarchicalIndexEntry) error {
				if position >= expected.count {
					return ErrClipboardHierarchicalIntegrity
				}
				key, payload, e := expected.read(ctx, position)
				if e != nil {
					return e
				}
				if hex.EncodeToString(key[:]) != entry.Key || payload != hierarchicalLocatorPayload(entry.Row) {
					return ErrClipboardHierarchicalIntegrity
				}
				position++
				report.IndexRecords[laneID]++
				return nil
			})
			if e != nil {
				return e
			}
			report.Shards++
		}
		report.DirectoryPages += it.Stats().Pages
	}
	if position != expected.count {
		return ErrClipboardHierarchicalIntegrity
	}
	for i, n := range report.IndexRecords {
		want := report.Counts[4]
		if i < 5 {
			want = report.Counts[i]
		}
		if n != want {
			return ErrClipboardHierarchicalIntegrity
		}
	}
	return ctx.Err()
}

// AuditHistorySegmentIndex is reached by history-segment-index-audit. It keeps
// the existing source owner/witness lock, clean catalog selection, canonical
// legacy parser, original digests, independent directories and final handle
// checks. Its temporary w7-pc1 objects are NEVER selected as history authority.
func AuditHistorySegmentIndex(ctx context.Context, root, required, primary, replica string, revision int64) (result ClipboardHierarchicalIndexAudit, err error) {
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		if w.record.State != "clean" {
			return ErrHistorySegments
		}
		record, e := findArchive(ctx, w, revision)
		if e != nil {
			return e
		}
		if !boundedRolloverRecord(record) {
			return ErrClipboardHierarchicalLimit
		}
		pair := &segmentAuthorityPair{record: record}
		defer func() { e = errors.Join(e, pair.close(), ctx.Err()) }()
		for i, path := range []string{primary, replica} {
			pair.dirs[i], e = openArchiveDirectory(root, w.path, path)
			if e != nil {
				return e
			}
		}
		if e = independentSegmentDirs(pair.dirs[0], pair.dirs[1]); e != nil {
			return e
		}
		var canonical []byte
		for i := range pair.dirs {
			m, e := pinHierarchicalAuditMembers(ctx, pair, i)
			if e != nil {
				return e
			}
			raw, e := encodeSegmentManifest(m)
			if e != nil {
				return e
			}
			if i == 0 {
				canonical = raw
			} else if !bytes.Equal(canonical, raw) {
				return ErrHistorySegments
			}
		}
		objects, e := newHierarchicalAuditObjects(pair.dirs[0].path)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, objects.file.Close()) }()
		actual, _, e := buildHierarchicalLocatorRun(ctx, pair, 0, w.binding)
		if e != nil {
			return e
		}
		roots, buildErr := buildHierarchicalAuditObjects(ctx, w.binding, actual, objects)
		closeErr := actual.close()
		if buildErr != nil || closeErr != nil {
			return errors.Join(buildErr, closeErr)
		}
		expected, _, e := buildHierarchicalLocatorRun(ctx, pair, 1, w.binding)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, expected.close()) }()
		sum := sha256.Sum256(canonical)
		report := ClipboardHierarchicalIndexAudit{Format: "aih-clipboard-history-index-audit/1", Revision: revision, ArchiveDigest: record.Digest, ManifestDigest: hex.EncodeToString(sum[:]), Counts: record.Counts, DerivedBytes: objects.end, Copies: 2}
		if e = compareHierarchicalAuditObjects(ctx, w.binding, roots, objects, expected, &report); e != nil {
			return e
		}
		if e = pair.validatePinned(ctx); e != nil {
			return e
		}
		current, e := findArchive(ctx, w, revision)
		if e != nil || current != record {
			return errors.Join(ErrHistorySegments, e)
		}
		report.Complete = true
		result = report
		return nil
	})
	if err != nil {
		return ClipboardHierarchicalIndexAudit{}, err
	}
	return result, nil
}

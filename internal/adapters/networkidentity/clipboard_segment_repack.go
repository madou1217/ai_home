package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const segmentRepackFormat = "aih-clipboard-history-repack-preview/1"

type segmentRepackRows struct {
	rows        []rolloverRow
	bytes       int64
	counts      [5]int64
	by          [5]map[string]int64
	first, last int64
}

func (s *segmentRepackRows) add(kind int, v []any, raw []byte) error {
	if kind < 0 || kind >= 5 || int64(len(s.rows)) >= rolloverRowLimit || int64(len(raw)+1) > rolloverByteLimit-s.bytes {
		return ErrHistorySegments
	}
	node := v[0].(string)
	if s.by[kind] == nil {
		s.by[kind] = make(map[string]int64)
	}
	s.by[kind][node]++
	if s.by[kind][node] > 16384 {
		return ErrHistorySegments
	}
	r := rolloverRow{kind: kind, node: node, raw: append([]byte(nil), raw...)}
	if kind == 0 {
		r.number = v[1].(int64)
	} else {
		r.id = v[1].(string)
	}
	if kind == 4 {
		r.number = v[2].(int64)
	}
	s.rows = append(s.rows, r)
	s.counts[kind]++
	s.bytes += int64(len(raw) + 1)
	return nil
}
func (s *segmentRepackRows) fits(other *segmentRepackRows, headerBytes int64) bool {
	if int64(len(s.rows)+len(other.rows)) > rolloverRowLimit || s.bytes+other.bytes > rolloverByteLimit-headerBytes {
		return false
	}
	for k, counts := range other.by {
		for node, n := range counts {
			if s.by[k][node]+n > 16384 {
				return false
			}
		}
	}
	return true
}
func (s *segmentRepackRows) join(other *segmentRepackRows) {
	if s.first == 0 {
		s.first = other.first
	}
	s.last = other.last
	s.rows = append(s.rows, other.rows...)
	s.bytes += other.bytes
	for k, n := range other.counts {
		s.counts[k] += n
		if s.by[k] == nil {
			s.by[k] = make(map[string]int64)
		}
		for node, v := range other.by[k] {
			s.by[k][node] += v
		}
	}
}
func repackHeader(binding string, revision int64, checkpoint string) ([]byte, error) {
	raw, e := json.Marshal(metadataLookupHeader{"aih-clipboard-metadata-archive/1", binding, revision, checkpoint})
	if e != nil {
		return nil, e
	}
	return append(raw, '\n'), nil
}

// Re-encode only the header. The five canonical row classes are moved
// verbatim, including fields deliberately omitted from the runtime index.
// The existing parser independently checks the resulting exact ordered bytes.
func (s *segmentRepackRows) pack(ctx context.Context, root, binding, checkpoint, mode string, revision int64, dst io.Writer) (result wire.HistorySegmentRepackPack, err error) {
	if s.first <= 0 || s.last < s.first || revision < s.last {
		return result, ErrHistorySegments
	}
	header, e := repackHeader(binding, revision, checkpoint)
	if e != nil {
		return result, e
	}
	sort.Slice(s.rows, func(i, j int) bool { return rolloverLess(s.rows[i], s.rows[j]) })
	archive := sha256.New()
	archive.Write(header)
	rows := sha256.New()
	rows.Write([]byte("aih-clipboard-history-repack-rows/1\x00"))
	delta := sha256.New()
	delta.Write([]byte("aih-clipboard-history-delta/1\x00"))
	for i, r := range s.rows {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		if i > 0 && !rolloverLess(s.rows[i-1], r) {
			return result, ErrHistorySegments
		}
		archive.Write(r.raw)
		archive.Write([]byte{'\n'})
		rows.Write(r.raw)
		rows.Write([]byte{'\n'})
		delta.Write(r.raw)
		delta.Write([]byte{'\n'})
	}
	record := wire.MetadataArchiveRecord{Version: 1, Revision: revision, CheckpointDigest: checkpoint, Counts: s.counts, Bytes: s.bytes + int64(len(header)), Digest: hex.EncodeToString(archive.Sum(nil)), PublicationMode: mode}
	if !boundedRolloverRecord(record) {
		return result, ErrHistorySegments
	}
	idx, e := newSegmentDiskIndex(ctx, root, record)
	if e != nil {
		return result, e
	}
	defer func() {
		err = errors.Join(err, idx.file.Close(), ctx.Err())
		if err != nil {
			result = wire.HistorySegmentRepackPack{}
		}
	}()
	verifyHash := sha256.New()
	verifyHash.Write([]byte("aih-clipboard-history-repack-rows/1\x00"))
	parser := &archiveLookupParser{ctx: ctx, binding: binding, record: record, key: archiveLookupKey{kind: 3}, diskIndex: idx, rowSink: func(_ int, _ []any, raw []byte) error {
		verifyHash.Write(raw)
		verifyHash.Write([]byte{'\n'})
		return nil
	}}
	splitter := newHistorySplitter(ctx, record, nil)
	write := func(b []byte) error {
		if _, e := parser.Write(b); e != nil {
			return e
		}
		if _, e := splitter.Write(b); e != nil {
			return e
		}
		if dst != nil {
			n, e := dst.Write(b)
			if e != nil {
				return e
			}
			if n != len(b) {
				return io.ErrShortWrite
			}
		}
		return nil
	}
	if e = write(header); e != nil {
		return result, e
	}
	for _, r := range s.rows {
		if e = write(r.raw); e != nil {
			return result, e
		}
		if e = write([]byte{'\n'}); e != nil {
			return result, e
		}
	}
	if _, e = parser.finish(); e != nil {
		return result, e
	}
	m, e := splitter.finish()
	if e != nil {
		return result, e
	}
	digest := hex.EncodeToString(rows.Sum(nil))
	if digest != hex.EncodeToString(verifyHash.Sum(nil)) {
		return result, ErrHistorySegments
	}
	return wire.HistorySegmentRepackPack{FirstRevision: s.first, LastRevision: s.last, Manifest: m, RowsDigest: digest, DeltaDigest: hex.EncodeToString(delta.Sum(nil))}, nil
}

func repackPlanDigest(binding string, h segmentAuthorityHead, plan wire.HistorySegmentRepackPreview) (string, error) {
	plan.Digest = ""
	raw, e := json.Marshal(struct {
		Binding string
		Head    segmentAuthorityHead
		Plan    wire.HistorySegmentRepackPreview
	}{binding, h, plan})
	if e != nil {
		return "", e
	}
	hash := sha256.New()
	hash.Write([]byte(segmentRepackFormat + "\x00"))
	hash.Write(raw)
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// The complete prior chain must first pass independent witness, exact source
// reconciliation and cross-generation uniqueness checks. Then reread every
// authenticated generation, collecting at most two bounded groups, and
// greedily pack consecutive generations. No candidate files are published.
func PreviewSegmentRepack(ctx context.Context, root, required, expected string) (result wire.HistorySegmentRepackPreview, err error) {
	if !wire.ValidBackupDigest(expected) {
		return result, ErrHistorySegments
	}
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest || w.record.Revision >= rolloverRevisionLimit {
			return ErrHistorySegments
		}
		h, _, pair, index, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, false)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, index.closeRuntimeDisk(), pair.close()) }()
		if e = index.reconcile(ctx, source); e != nil {
			return e
		}
		result, e = buildSegmentRepack(ctx, root, w.witnessOwner, h, pair, index, expected, w.record.Revision, metadataPublicationMode(), false, nil)
		if e != nil {
			return e
		}

		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = checkSegmentMaintenanceHead(ctx, w.witnessOwner, h); e != nil {
			return e
		}
		return ctx.Err()
	})
	if err != nil {
		result = wire.HistorySegmentRepackPreview{}
	}
	return result, err
}

// Reuse the exact planner for preview, apply and interrupted recovery. The
// publication mode and prospective revision are inputs, so recovery can
// reproduce the approved plan without substituting the running revision.
func buildSegmentRepack(ctx context.Context, root string, w *witnessOwner, h segmentAuthorityHead, pair *segmentAuthorityPair, index *receiptIndex, expected string, revision int64, mode string, durable bool, capture func() (io.Writer, error)) (result wire.HistorySegmentRepackPreview, err error) {
	if index.history.disk == nil {
		return wire.HistorySegmentRepackPreview{}, ErrHistorySegments
	}
	log, e := h.generations()
	if e != nil {
		return wire.HistorySegmentRepackPreview{}, e
	}
	result = wire.HistorySegmentRepackPreview{Format: segmentRepackFormat, CheckpointDigest: expected, PreviousRevision: h.target().Revision, PreviousDigest: h.target().Digest, PreviousGenerations: len(log) + 1, PreviousMembers: pair.memberCounts(), Counts: index.history.disk.counts, Packs: []wire.HistorySegmentRepackPack{}}
	// Reserve the maximum header length used by any prospective group,
	// including the final pack's current witness revision.
	header, e := repackHeader(w.binding, revision, expected)
	if e != nil {
		return wire.HistorySegmentRepackPreview{}, e
	}
	var group segmentRepackRows
	var totals [5]int64
	emit := func(rev int64) error {
		var dst io.Writer
		if capture != nil {
			var e error
			dst, e = capture()
			if e != nil {
				return e
			}
		}
		p, e := group.pack(ctx, root, w.binding, expected, mode, rev, dst)
		if e != nil {
			return e
		}
		result.Packs = append(result.Packs, p)
		for i, n := range p.Manifest.Source.Counts {
			totals[i] += n
		}
		group = segmentRepackRows{}
		return nil
	}
	for i := 0; i <= len(log); i++ {
		p := pair
		commitment, previous := h.ChainDigest, h.basePrevious()
		var expectedGeneration wire.HistorySegmentGeneration
		if i > 0 {
			expectedGeneration = log[i-1]
			p = pair.child(expectedGeneration.Source)
			commitment, previous = expectedGeneration.Digest, expectedGeneration.PreviousDigest
		}
		part := segmentRepackRows{first: p.record.Revision, last: p.record.Revision}
		_, actual, e := p.loadGenerationRows(ctx, w, commitment, previous, durable, pair.remainingPins(p), part.add)
		if e != nil || part.counts != p.record.Counts || (i > 0 && actual != expectedGeneration) {
			return wire.HistorySegmentRepackPreview{}, ErrHistorySegments
		}
		if !group.fits(&part, int64(len(header))) {
			if group.first == 0 {
				return wire.HistorySegmentRepackPreview{}, ErrHistorySegments
			}
			if e = emit(group.last); e != nil {
				return wire.HistorySegmentRepackPreview{}, e
			}
		}
		if !group.fits(&part, int64(len(header))) {
			return wire.HistorySegmentRepackPreview{}, ErrHistorySegments
		}
		group.join(&part)
	}
	if e = emit(revision); e != nil {
		return wire.HistorySegmentRepackPreview{}, e
	}
	if totals != result.Counts || len(result.Packs) > result.PreviousGenerations {
		return wire.HistorySegmentRepackPreview{}, ErrHistorySegments
	}
	var size, members int64
	for _, p := range result.Packs {
		size += p.Manifest.Source.Bytes
		members += int64(len(p.Manifest.Segments) + 1)
	}
	if size > segmentAppendTotalBytes || members > segmentAppendPinnedLimit {
		return wire.HistorySegmentRepackPreview{}, ErrHistorySegments
	}
	result.ReducesGenerations = len(result.Packs) < result.PreviousGenerations
	result.Digest, e = repackPlanDigest(w.binding, h, result)
	if e != nil {
		return wire.HistorySegmentRepackPreview{}, e
	}
	return result, ctx.Err()
}

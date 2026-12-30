package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

type hierarchicalRootUnitView struct {
	unit     ClipboardHierarchicalUnit
	archive  ClipboardHierarchicalArchive
	manifest wire.HistorySegmentManifest
	parts    []ClipboardHierarchicalRef
}

type hierarchicalRootGraph struct {
	store *hierarchicalRootStore
	side  int
	root  ClipboardHierarchicalRoot
	units []hierarchicalRootUnitView
}

func (s *hierarchicalRootStore) iterator(ctx context.Context, side int, root ClipboardHierarchicalRef, binding, namespace string) (*ClipboardHierarchicalIterator, error) {
	return NewClipboardHierarchicalIterator(ctx, s.loader(side), root, binding, namespace, ClipboardHierarchicalBudget{MaxPages: s.policy.Caps.MaxObjects, MaxBytes: s.policy.Caps.MaxPhysicalBytesPerCopy, MaxLeaves: s.policy.Caps.MaxUniqueRows})
}

// F1 visits the actual directory graph on each copy, including every unit,
// segment, provenance record and all seven lane roots. Expected selectedUnits
// comes from the current leased v10 source, never a candidate's own manifest.
func inspectHierarchicalRootGraph(ctx context.Context, s *hierarchicalRootStore, side int, rootRef ClipboardHierarchicalRef, seal hierarchicalStageSeal, sourceAnchor ClipboardHierarchicalRef, provenance int64) (g *hierarchicalRootGraph, err error) {
	raw, e := s.readSide(ctx, rootRef, side)
	if e != nil {
		return nil, e
	}
	r, e := DecodeClipboardHierarchicalRoot(raw, rootRef)
	if e != nil || r.Binding != seal.Binding || r.HistoryEpoch != 1 || r.Previous != nil || r.Origin != sourceAnchor || r.Totals.ProvenanceItems != provenance {
		return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
	}
	raw, e = s.readSide(ctx, r.Policy, side)
	if e != nil {
		return nil, e
	}
	policy, e := DecodeClipboardHierarchicalRootPolicy(raw, r.Policy)
	if e != nil || policy != s.policy {
		return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
	}
	raw, e = s.readSide(ctx, r.Copies, side)
	var copies hierarchicalCopySet
	if e != nil || clipboardHierarchicalDecode(raw, &copies) != nil || !copies.valid() || copies.Binding != seal.Binding || copies.Primary.ID != s.identities[0].CopyID || copies.Replica.ID != s.identities[1].CopyID {
		return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
	}
	canonical, ref, e := encodeHierarchicalOriginObject(copies, "copy-set")
	if e != nil || ref != r.Copies || !bytes.Equal(raw, canonical) {
		return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	raw, e = s.readSide(ctx, r.Origin, side)
	var anchor hierarchicalSourceAnchor
	if e != nil || clipboardHierarchicalDecode(raw, &anchor) != nil || !anchor.valid() || anchor.Binding != seal.Binding || anchor.SourceCheckpoint != seal.SourceCheckpoint || anchor.SourceWitness != seal.SourceWitness || anchor.Head != seal.SelectedHead || anchor.ProvenanceInventory != r.Provenance || len(anchor.SelectedUnits) != len(seal.Units) {
		return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
	}
	canonical, ref, e = encodeHierarchicalOriginObject(anchor, "source-anchor")
	if e != nil || ref != r.Origin || !bytes.Equal(raw, canonical) {
		return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	g = &hierarchicalRootGraph{store: s, side: side, root: r, units: make([]hierarchicalRootUnitView, 0, len(seal.Units))}
	it, e := s.iterator(ctx, side, r.Authority, r.Binding, "authority")
	if e != nil {
		return nil, e
	}
	var previous *ClipboardHierarchicalRef
	var rawBytes int64
	for {
		leaf, e := it.Next()
		if e == io.EOF {
			if !it.Stats().Complete {
				return nil, ErrClipboardHierarchicalIntegrity
			}
			break
		}
		if e != nil {
			return nil, e
		}
		index := len(g.units)
		var key [8]byte
		binary.BigEndian.PutUint64(key[:], uint64(index+1))
		if index >= len(seal.Units) || leaf.Key != hex.EncodeToString(key[:]) || leaf.Reference != seal.Units[index] || anchor.SelectedUnits[index] != leaf.Reference {
			return nil, ErrClipboardHierarchicalIntegrity
		}
		raw, e := s.readSide(ctx, leaf.Reference, side)
		if e != nil {
			return nil, e
		}
		unit, e := DecodeClipboardHierarchicalUnit(raw, leaf.Reference)
		if e != nil || unit.Binding != r.Binding || unit.Generation != int64(index+1) || unit.Epoch != 1 || unit.Origin != "selected-v10" || (unit.Previous == nil) != (previous == nil) || unit.Previous != nil && *unit.Previous != *previous {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		for _, earlier := range g.units {
			if earlier.unit.Archive == unit.Archive {
				return nil, ErrClipboardHierarchicalIntegrity
			}
		}
		raw, e = s.readSide(ctx, unit.Archive, side)
		if e != nil {
			return nil, e
		}
		archive, e := DecodeClipboardHierarchicalArchive(raw, unit.Archive)
		if e != nil || archive.Binding != r.Binding || unit.LegacyGeneration == nil || archive.LegacySource != unit.LegacyGeneration.Source {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		raw, e = s.readSide(ctx, archive.Manifest, side)
		var manifest wire.HistorySegmentManifest
		if e != nil || json.Unmarshal(raw, &manifest) != nil || validateSegmentManifest(manifest, archive.LegacySource) != nil {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		canonical, e := encodeSegmentManifest(manifest)
		sum := sha256.Sum256(raw)
		if e != nil || !bytes.Equal(raw, canonical) || hex.EncodeToString(sum[:]) != unit.LegacyGeneration.ManifestDigest {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		parts, e := s.iterator(ctx, side, archive.Parts, r.Binding, "segments")
		if e != nil {
			return nil, e
		}
		view := hierarchicalRootUnitView{unit: unit, archive: archive, manifest: manifest}
		for {
			part, e := parts.Next()
			if e == io.EOF {
				if !parts.Stats().Complete {
					return nil, ErrClipboardHierarchicalIntegrity
				}
				break
			}
			if e != nil {
				return nil, e
			}
			ordinal := len(view.parts) + 1
			binary.BigEndian.PutUint64(key[:], uint64(ordinal))
			if ordinal > len(manifest.Segments) || part.Key != hex.EncodeToString(key[:]) || !clipboardHierarchicalValidRef(part.Reference, "legacy-part") || part.Reference.ByteLength != manifest.Segments[ordinal-1].Bytes {
				return nil, ErrClipboardHierarchicalIntegrity
			}
			view.parts = append(view.parts, part.Reference)
		}
		if len(view.parts) != len(manifest.Segments) || archive.LegacySource.Bytes > s.policy.Caps.MaxRawArchiveBytes-rawBytes {
			return nil, ErrClipboardHierarchicalLimit
		}
		rawBytes += archive.LegacySource.Bytes
		g.units = append(g.units, view)
		copyRef := leaf.Reference
		previous = &copyRef
	}
	if len(g.units) != len(seal.Units) || r.Totals.Generations != int64(len(g.units)) || r.Totals.Epochs != 1 || r.Totals.RawArchiveBytes != rawBytes {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	// Provenance is deliberately a different traversal and cannot contribute
	// a unit or row to the authority/index flow.
	prov, e := s.iterator(ctx, side, r.Provenance, r.Binding, "provenance")
	if e != nil {
		return nil, e
	}
	var count int64
	for {
		leaf, e := prov.Next()
		if e == io.EOF {
			if !prov.Stats().Complete || count != provenance {
				return nil, ErrClipboardHierarchicalIntegrity
			}
			break
		}
		if e != nil {
			return nil, e
		}
		raw, e := s.readSide(ctx, leaf.Reference, side)
		var item hierarchicalProvenanceItem
		if e != nil || clipboardHierarchicalDecode(raw, &item) != nil || !item.valid() || item.Binding != r.Binding || leaf.Key != leaf.Reference.ObjectDigest {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		canonical, ref, e := encodeHierarchicalOriginObject(item, "provenance-item")
		if e != nil || ref != leaf.Reference || !bytes.Equal(raw, canonical) {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		raw, e = s.readSide(ctx, item.RecordBytes, side)
		var record wire.MetadataArchiveRecord
		if e != nil || json.Unmarshal(raw, &record) != nil || !validArchiveRecord(record) {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		canonical, e = json.Marshal(record) // legacy catalog bytes have NO LF
		if e != nil || !bytes.Equal(raw, canonical) {
			return nil, ErrClipboardHierarchicalIntegrity
		}
		if item.Archive != nil {
			raw, e = s.readSide(ctx, *item.Archive, side)
			if e != nil {
				return nil, e
			}
			archive, e := DecodeClipboardHierarchicalArchive(raw, *item.Archive)
			if e != nil || archive.LegacySource != record || archive.Binding != r.Binding {
				return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
			}
		}
		count++
	}
	return g, ctx.Err()
}

func hierarchicalRootRowSlice(part []byte, row ClipboardHierarchicalRowRef) ([]byte, error) {
	if !row.valid() || row.Offset > int64(len(part)) || row.Length > int64(len(part))-row.Offset || row.Offset > 0 && part[row.Offset-1] != '\n' || row.Part == 1 && row.Offset <= int64(bytes.IndexByte(part, '\n')) {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	raw := part[row.Offset : row.Offset+row.Length]
	if len(raw) < 2 || raw[len(raw)-1] != '\n' || bytes.IndexByte(raw[:len(raw)-1], '\n') >= 0 {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	sum := sha256.Sum256(raw[:len(raw)-1])
	if hex.EncodeToString(sum[:]) != row.RowDigest {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	return raw, nil
}

func (g *hierarchicalRootGraph) row(ctx context.Context, ref ClipboardHierarchicalRowRef) ([]byte, error) {
	if !ref.valid() || ref.Generation > int64(len(g.units)) {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	unit := g.units[ref.Generation-1]
	if ref.Part > int64(len(unit.parts)) {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	raw, e := g.store.readSide(ctx, unit.parts[ref.Part-1], g.side)
	if e != nil {
		return nil, e
	}
	return hierarchicalRootRowSlice(raw, ref)
}

func hierarchicalRootSourceRow(ctx context.Context, pair *segmentAuthorityPair, head segmentAuthorityHead, side int, row ClipboardHierarchicalRowRef) ([]byte, error) {
	log, e := head.generations()
	if e != nil || !row.valid() || row.Generation > int64(len(log)+1) {
		return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	selected := pair
	if row.Generation > 1 {
		selected = pair.child(log[row.Generation-2].Source)
	}
	if row.Part > 63 {
		return nil, ErrClipboardHierarchicalLimit
	}
	dir := selected.dirs[side]
	raw, e := selected.readPinned(side)(ctx, dir, segmentFilename(dir, selected.record.Revision, int(row.Part)), segmentByteLimit)
	if e != nil {
		return nil, e
	}
	return hierarchicalRootRowSlice(raw, row)
}

// F3 re-parses the COMPLETE original row, not a projection. Both source and
// candidate bytes must agree and each lane key must be derived from its types.
func decodeHierarchicalRootRow(raw []byte) (int, []any, error) {
	var row metadataLookupRow
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || json.Unmarshal(raw[:len(raw)-1], &row) != nil {
		return 0, nil, ErrClipboardHierarchicalFormat
	}
	kind := -1
	for i, spec := range metadataQueries {
		if row.Table == spec.name {
			kind = i
			break
		}
	}
	if kind < 0 || len(row.Values) != len(metadataQueries[kind].types) {
		return 0, nil, ErrClipboardHierarchicalFormat
	}
	values := make([]any, len(row.Values))
	for i, field := range []byte(metadataQueries[kind].types) {
		switch field {
		case 'i':
			var v int64
			if json.Unmarshal(row.Values[i], &v) != nil {
				return 0, nil, ErrClipboardHierarchicalFormat
			}
			values[i] = v
		case 'a', 'd':
			var v []byte
			if json.Unmarshal(row.Values[i], &v) != nil {
				return 0, nil, ErrClipboardHierarchicalFormat
			}
			values[i] = v
		default:
			var v string
			if json.Unmarshal(row.Values[i], &v) != nil {
				return 0, nil, ErrClipboardHierarchicalFormat
			}
			values[i] = v
		}
		if !archiveField(values[i], field) {
			return 0, nil, ErrClipboardHierarchicalFormat
		}
	}
	canonical, e := json.Marshal(struct {
		Table  string `json:"table"`
		Values []any  `json:"values"`
	}{row.Table, values})
	if e != nil || !bytes.Equal(raw[:len(raw)-1], canonical) || !validMetadataArchiveRow(row.Table, values) {
		return 0, nil, ErrClipboardHierarchicalFormat
	}
	return kind, values, nil
}

func hierarchicalRootRowKey(kind, lane int, v []any) (segmentIndexKey, error) {
	node := v[0].(string)
	if lane == 5 && kind == 4 {
		return runtimeSeqKey(v[2].(int64)), nil
	}
	if lane == 6 && kind == 4 {
		return runtimePageKey(node, v[2].(int64)), nil
	}
	if lane != kind {
		return segmentIndexKey{}, ErrClipboardHierarchicalIntegrity
	}
	id := ""
	if kind == 0 {
		id = strconv.FormatInt(v[1].(int64), 10)
	} else {
		id = v[1].(string)
	}
	return makeSegmentIndexKey(kind, node, id)
}

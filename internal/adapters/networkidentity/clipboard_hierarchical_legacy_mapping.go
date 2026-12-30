package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Read each original manifest and part from retained read-only descriptors.
// The old parser independently validates all original rows, the whole archive,
// delta and old commitment. Derived object digests NEVER replace old digests.
func deriveHierarchicalLegacyArchive(ctx context.Context, p *segmentAuthorityPair, side int, binding, commitment, previous string) (archive ClipboardHierarchicalArchive, g wire.HistorySegmentGeneration, err error) {
	d := p.dirs[side]
	index, e := newSegmentDiskIndex(ctx, d.path, p.record)
	if e != nil {
		return archive, g, e
	}
	defer func() {
		err = errors.Join(err, index.file.Close(), ctx.Err())
		if err != nil {
			archive = ClipboardHierarchicalArchive{}
			g = wire.HistorySegmentGeneration{}
		}
	}()
	delta := newSegmentChainDelta(nil, [5]int64{}, 0)
	parser := &archiveLookupParser{ctx: ctx, binding: binding, record: p.record, key: archiveLookupKey{kind: 3}, diskIndex: index, rowSink: delta.row}
	points := make([]ClipboardHierarchicalPoint, 0, len(p.pinned[side])-1)
	var manifestRef ClipboardHierarchicalRef
	var manifestDigest string
	read := p.readPinned(side)
	reader := func(ctx context.Context, d *archiveDirectory, path string, limit int64) ([]byte, error) {
		raw, e := read(ctx, d, path, limit)
		if e != nil {
			return nil, e
		}
		if path == segmentManifestFilename(d, p.record.Revision) {
			manifestRef = ClipboardHierarchicalRef{"legacy-manifest", clipboardHierarchicalDigest("legacy-manifest", raw), int64(len(raw))}
			sum := sha256.Sum256(raw)
			manifestDigest = hex.EncodeToString(sum[:])
		} else {
			ordinal := len(points) + 1
			if path != segmentFilename(d, p.record.Revision, ordinal) {
				return nil, ErrHistorySegments
			}
			var key [8]byte
			binary.BigEndian.PutUint64(key[:], uint64(ordinal))
			ref := ClipboardHierarchicalRef{"legacy-part", clipboardHierarchicalDigest("legacy-part", raw), int64(len(raw))}
			points = append(points, ClipboardHierarchicalPoint{Key: hex.EncodeToString(key[:]), Value: ref})
		}
		return raw, nil
	}
	manifest, e := verifyHistorySegmentsUsingReader(ctx, d, binding, p.record, parser, reader)
	if e != nil {
		return archive, g, e
	}
	if e = delta.finish(p.record); e != nil {
		return archive, g, e
	}
	if len(points) != len(manifest.Segments) || len(points) == 0 {
		return archive, g, ErrHistorySegments
	}
	g = wire.HistorySegmentGeneration{Source: p.record, ManifestDigest: manifestDigest, PreviousDigest: previous, DeltaCounts: delta.added, DeltaBytes: delta.bytes, DeltaDigest: hex.EncodeToString(delta.hash.Sum(nil))}
	if previous == strings.Repeat("0", 64) {
		g.Digest, e = segmentChainCommitment(binding, g)
	} else {
		g.Digest, e = segmentAppendCommitment(binding, g)
	}
	if e != nil || g.Digest != commitment {
		return archive, g, errors.Join(ErrHistorySegments, e)
	}
	page := ClipboardHierarchicalPage{Binding: binding, Tree: "segments", Points: points}
	raw, parts, e := EncodeClipboardHierarchicalPage(page)
	if e != nil {
		return archive, g, e
	}
	decoded, e := DecodeClipboardHierarchicalPage(raw, parts)
	if e != nil || decoded.Tree != "segments" || len(decoded.Points) != len(manifest.Segments) {
		return archive, g, errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	archive = ClipboardHierarchicalArchive{clipboardHierarchicalFormat + "/archive", binding, p.record, manifestRef, parts}
	raw, ref, e := EncodeClipboardHierarchicalArchive(archive)
	if e != nil {
		return archive, g, e
	}
	actual, e := DecodeClipboardHierarchicalArchive(raw, ref)
	if e != nil || actual != archive || g.Source != archive.LegacySource {
		return archive, g, errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	return archive, g, nil
}

// Keep the existing aggregate selected-authority pin limit across ALL units,
// not 64 new handles per generation hidden behind a local helper's bound.
func pinHierarchicalSelectedUnit(ctx context.Context, root, p *segmentAuthorityPair) error {
	remaining := root.remainingPins(p)
	for side, d := range p.dirs {
		raw, e := readSegmentMember(ctx, d, segmentManifestFilename(d, p.record.Revision), segmentManifestLimit)
		if e != nil {
			return e
		}
		var proposed wire.HistorySegmentManifest
		if json.Unmarshal(raw, &proposed) != nil || validateSegmentManifest(proposed, p.record) != nil {
			return ErrHistorySegments
		}
		canonical, e := encodeSegmentManifest(proposed)
		if e != nil || !bytes.Equal(raw, canonical) {
			return ErrHistorySegments
		}
		if len(proposed.Segments)+1 > remaining[side] {
			return ErrClipboardHierarchicalLimit
		}
		actual, e := pinHierarchicalAuditMembers(ctx, p, side)
		if e != nil {
			return e
		}
		checked, e := encodeSegmentManifest(actual)
		if e != nil || !bytes.Equal(raw, checked) {
			return ErrHistorySegments
		}
	}
	return ctx.Err()
}

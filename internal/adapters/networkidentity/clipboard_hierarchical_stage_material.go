package networkidentity

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

func (s *hierarchicalStageStore) materialize(ctx context.Context, binding string, head segmentAuthorityHead, pair *segmentAuthorityPair, counts [5]int64, seal *hierarchicalStageSeal) error {
	rawHead, e := json.Marshal(head) // legacy-head has NO newly appended LF
	if e != nil {
		return e
	}
	seal.SelectedHead = ClipboardHierarchicalRef{"legacy-head", clipboardHierarchicalDigest("legacy-head", rawHead), int64(len(rawHead))}
	if e = s.put(ctx, rawHead, seal.SelectedHead); e != nil {
		return e
	}
	log, e := head.generations()
	if e != nil || len(log)+1 > segmentAppendGenerationLimit {
		return errors.Join(ErrHistorySegments, e)
	}
	seal.Units = make([]ClipboardHierarchicalRef, 0, len(log)+1)
	seenArchives := make(map[ClipboardHierarchicalRef]bool, len(log)+1)
	var previous *ClipboardHierarchicalRef
	for i := 0; i <= len(log); i++ {
		p := pair
		commitment, predecessor := head.ChainDigest, head.basePrevious()
		if i > 0 {
			g := log[i-1]
			p = pair.child(g.Source)
			commitment, predecessor = g.Digest, g.PreviousDigest
		}
		if e = pinHierarchicalSelectedUnit(ctx, pair, p); e != nil {
			return e
		}
		a, g, e := deriveHierarchicalLegacyArchive(ctx, p, 0, binding, commitment, predecessor)
		if e != nil {
			return e
		}
		b, other, e := deriveHierarchicalLegacyArchive(ctx, p, 1, binding, commitment, predecessor)
		if e != nil || a != b || g != other || i > 0 && g != log[i-1] {
			return errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		if e = s.copyMembers(ctx, p, binding, a); e != nil {
			return e
		}
		raw, archiveRef, e := EncodeClipboardHierarchicalArchive(a)
		if e != nil || seenArchives[archiveRef] {
			return errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		if e = s.put(ctx, raw, archiveRef); e != nil {
			return e
		}
		seenArchives[archiveRef] = true
		unit := ClipboardHierarchicalUnit{Format: clipboardHierarchicalFormat + "/unit", Binding: binding, Generation: int64(i + 1), Epoch: 1, Previous: previous, Archive: archiveRef, Origin: "selected-v10", LegacyGeneration: &g}
		raw, unitRef, e := EncodeClipboardHierarchicalUnit(unit)
		if e != nil {
			return e
		}
		if e = s.put(ctx, raw, unitRef); e != nil {
			return e
		}
		seal.Units = append(seal.Units, unitRef)
		previous = &unitRef
	}
	seal.Objects = hierarchicalStageInventory(s.objects)
	seal.ObjectBytes = s.bytes
	for i, n := range counts {
		seal.Counts[i] = strconv.FormatInt(n, 10)
	}
	if s.want != nil && len(s.want) != len(s.objects) {
		return ErrClipboardHierarchicalStage
	}
	return ctx.Err()
}

// Both original copies are compared byte-for-byte before either new copy can
// receive a member. Legacy digests, complete rows and LF bytes stay unchanged.
func (s *hierarchicalStageStore) copyMembers(ctx context.Context, p *segmentAuthorityPair, binding string, archive ClipboardHierarchicalArchive) error {
	readPair := func(ordinal int, limit int64) ([]byte, error) {
		var pair [2][]byte
		for side, d := range p.dirs {
			path := segmentManifestFilename(d, p.record.Revision)
			if ordinal > 0 {
				path = segmentFilename(d, p.record.Revision, ordinal)
			}
			raw, e := p.readPinned(side)(ctx, d, path, limit)
			if e != nil {
				return nil, e
			}
			pair[side] = raw
		}
		if !bytes.Equal(pair[0], pair[1]) {
			return nil, ErrClipboardHierarchicalIntegrity
		}
		return pair[0], nil
	}
	manifestRaw, e := readPair(0, segmentManifestLimit)
	if e != nil {
		return e
	}
	manifestRef := ClipboardHierarchicalRef{"legacy-manifest", clipboardHierarchicalDigest("legacy-manifest", manifestRaw), int64(len(manifestRaw))}
	if manifestRef != archive.Manifest {
		return ErrClipboardHierarchicalIntegrity
	}
	var manifest wire.HistorySegmentManifest
	if json.Unmarshal(manifestRaw, &manifest) != nil || validateSegmentManifest(manifest, archive.LegacySource) != nil {
		return ErrHistorySegments
	}
	if e = s.put(ctx, manifestRaw, manifestRef); e != nil {
		return e
	}
	points := make([]ClipboardHierarchicalPoint, 0, len(manifest.Segments))
	for _, part := range manifest.Segments {
		raw, e := readPair(part.Ordinal, segmentByteLimit)
		if e != nil {
			return e
		}
		ref := ClipboardHierarchicalRef{"legacy-part", clipboardHierarchicalDigest("legacy-part", raw), int64(len(raw))}
		if e = s.put(ctx, raw, ref); e != nil {
			return e
		}
		var key [8]byte
		binary.BigEndian.PutUint64(key[:], uint64(part.Ordinal))
		points = append(points, ClipboardHierarchicalPoint{Key: hex.EncodeToString(key[:]), Value: ref})
	}
	page := ClipboardHierarchicalPage{Binding: binding, Tree: "segments", Points: points}
	raw, ref, e := EncodeClipboardHierarchicalPage(page)
	if e != nil || ref != archive.Parts {
		return errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	return s.put(ctx, raw, ref)
}

package networkidentity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrClipboardHierarchicalOrigin = errors.New("clipboard_hierarchical_origin_refused: no authority switch; retain partial control roots and all original history")

// This receipt describes origin components for a future IMPORT. It is not a
// Root, executable policy, witness admission, freshness certificate or GC grant.
type ClipboardHierarchicalOriginResult struct {
	Format             string                   `json:"format"`
	State              string                   `json:"state"`
	OriginSeal         string                   `json:"originSeal"`
	StageSeal          string                   `json:"stageSeal"`
	SourceCheckpoint   string                   `json:"sourceCheckpoint"`
	WitnessRevision    int64                    `json:"witnessRevision,string"`
	SourceAnchor       ClipboardHierarchicalRef `json:"sourceAnchor"`
	CopySet            ClipboardHierarchicalRef `json:"copySet"`
	Provenance         ClipboardHierarchicalRef `json:"provenance"`
	Objects            int64                    `json:"objects,string"`
	ObjectBytesPerCopy int64                    `json:"objectBytesPerCopy,string"`
	CatalogRecords     int64                    `json:"catalogRecords,string"`
	RetainedArchives   int64                    `json:"retainedArchives,string"`
	CatalogOnlyRecords int64                    `json:"catalogOnlyRecords,string"`
	SourceUnchanged    bool                     `json:"sourceUnchanged"`
	AuthorityAdmission bool                     `json:"authorityAdmission"`
	RootRegistered     bool                     `json:"rootRegistered"`
}

// RegisterClipboardHierarchicalOrigin writes two NEW control roots. The staged
// history remains read-only; it is neither copied over, rewritten nor retired.
// expectedOrigin is empty for creation and caller-pinned for an explicit reopen.
func RegisterClipboardHierarchicalOrigin(ctx context.Context, root, required, expected, stageSeal, expectedOrigin string, stagePaths, controlPaths [2]string, approval ClipboardHierarchicalOriginApproval) (result ClipboardHierarchicalOriginResult, err error) {
	if !approval.valid() || approval.StageSeal != stageSeal || !clipboardHierarchicalHex(stageSeal, 64, true) || expectedOrigin != "" && !clipboardHierarchicalHex(expectedOrigin, 64, true) {
		return result, ErrClipboardHierarchicalOrigin
	}
	if e := ctx.Err(); e != nil {
		return result, e
	}
	request, e := json.Marshal(approval)
	if e != nil {
		return result, e
	}
	request = append(request, '\n')
	// Apply the same bounded, canonical input contract to direct library
	// callers as to the public CLI. Neither can bypass parser/resource limits.
	if _, e = DecodeClipboardHierarchicalOriginApproval(request); e != nil {
		return result, e
	}
	complete := func(ctx context.Context, stage *hierarchicalStageStore, seal hierarchicalStageSeal, w *fenceWitness, head segmentAuthorityHead, _ hierarchicalStageSelection) error {
		if approval.Binding != seal.Binding || approval.WitnessRevision != seal.SourceWitness.Revision {
			return ErrClipboardHierarchicalOrigin
		}
		// Both the legacy authority and the actual staged data are protected from
		// destination ancestry/aliasing. New object descriptors contain no paths.
		if e := hierarchicalStagePaths(root, w.path, head, controlPaths); e != nil {
			return e
		}
		stageHead := head
		stageHead.Primary = stage.dirs[0].path
		stageHead.Replica = stage.dirs[1].path
		if e := hierarchicalStagePaths(root, w.path, stageHead, controlPaths); e != nil {
			return e
		}
		objects, anchor, copies, provenance, e := deriveHierarchicalOrigin(ctx, stage, seal, w, approval)
		if e != nil {
			return e
		}
		refs := make(map[ClipboardHierarchicalRef]bool, len(objects.raw))
		for ref := range objects.raw {
			refs[ref] = true
		}
		record := hierarchicalOriginSeal{Format: hierarchicalOriginFormat, Purpose: "import-origin-only", StageSeal: stageSeal, ApprovalDigest: hierarchicalOriginDigest("approval", request), Binding: seal.Binding, SourceCheckpoint: seal.SourceCheckpoint, SourceWitness: seal.SourceWitness, SourceAnchor: anchor, CopySet: copies, Provenance: provenance, Objects: hierarchicalStageInventory(refs), ObjectBytes: objects.bytes}
		raw, digest, e := encodeHierarchicalOriginSeal(record)
		if e != nil || expectedOrigin != "" && expectedOrigin != digest {
			return errors.Join(ErrClipboardHierarchicalOrigin, e)
		}
		if e = persistHierarchicalOrigin(ctx, root, w.path, stage, seal.Copies, controlPaths, record, raw, objects, expectedOrigin != ""); e != nil {
			return e
		}
		state := "source-bound-origin-prepared"
		if expectedOrigin != "" {
			state = "verified-current-origin"
		}
		var retained int64
		for _, item := range approval.Inventory {
			if item.Availability == "bytes-retained" {
				retained++
			}
		}
		result = ClipboardHierarchicalOriginResult{
			Format: hierarchicalOriginFormat, State: state, OriginSeal: digest, StageSeal: stageSeal,
			SourceCheckpoint: seal.SourceCheckpoint, WitnessRevision: seal.SourceWitness.Revision,
			SourceAnchor: anchor, CopySet: copies, Provenance: provenance,
			Objects: int64(len(objects.raw)), ObjectBytesPerCopy: objects.bytes,
			CatalogRecords: int64(len(approval.Inventory)), RetainedArchives: retained,
			CatalogOnlyRecords: int64(len(approval.Inventory)) - retained,
		}
		return nil
	}
	_, err = selectedHistoryMaterialWithCompletion(ctx, root, required, expected, stageSeal, stagePaths, complete)
	if err != nil {
		return ClipboardHierarchicalOriginResult{}, errors.Join(ErrClipboardHierarchicalOrigin, err)
	}
	result.SourceUnchanged = true // only AFTER completion close and final source/stage checks
	return result, nil
}

func hierarchicalStageObjectBytes(ctx context.Context, s *hierarchicalStageStore, ref ClipboardHierarchicalRef) ([]byte, error) {
	if !s.objects[ref] {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	parts, name := hierarchicalStageObjectPath(ref)
	var first []byte
	for side, d := range s.dirs {
		raw, e := hierarchicalStageRead(ctx, d.lease, parts, name, ref.ByteLength)
		if e != nil || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest || side > 0 && !bytes.Equal(first, raw) {
			return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		first = raw
	}
	return first, nil
}

func deriveHierarchicalOrigin(ctx context.Context, stage *hierarchicalStageStore, seal hierarchicalStageSeal, w *fenceWitness, approval ClipboardHierarchicalOriginApproval) (*hierarchicalOriginObjects, ClipboardHierarchicalRef, ClipboardHierarchicalRef, ClipboardHierarchicalRef, error) {
	empty := ClipboardHierarchicalRef{}
	fail := func(e error) (*hierarchicalOriginObjects, ClipboardHierarchicalRef, ClipboardHierarchicalRef, ClipboardHierarchicalRef, error) {
		return nil, empty, empty, empty, e
	}
	actual, e := archiveCatalog(ctx, w.witnessOwner)
	if e != nil || len(actual) != len(approval.Inventory) {
		return fail(errors.Join(ErrClipboardHierarchicalOrigin, e))
	}
	selected := make(map[wire.MetadataArchiveRecord]ClipboardHierarchicalRef, len(seal.Units))
	for _, ref := range seal.Units {
		raw, e := hierarchicalStageObjectBytes(ctx, stage, ref)
		if e != nil {
			return fail(e)
		}
		unit, e := DecodeClipboardHierarchicalUnit(raw, ref)
		if e != nil {
			return fail(e)
		}
		raw, e = hierarchicalStageObjectBytes(ctx, stage, unit.Archive)
		if e != nil {
			return fail(e)
		}
		archive, e := DecodeClipboardHierarchicalArchive(raw, unit.Archive)
		if e != nil {
			return fail(e)
		}
		if _, exists := selected[archive.LegacySource]; exists {
			return fail(ErrClipboardHierarchicalIntegrity)
		}
		selected[archive.LegacySource] = unit.Archive
	}
	objects := &hierarchicalOriginObjects{raw: make(map[ClipboardHierarchicalRef][]byte)}
	points := make([]ClipboardHierarchicalPoint, 0, len(actual))
	retained := 0
	for i, r := range actual {
		choice := approval.Inventory[i]
		if choice.Record != r {
			return fail(ErrClipboardHierarchicalOrigin)
		}
		raw, e := json.Marshal(r)
		if e != nil {
			return fail(e)
		}
		// archiveCatalog already proved these are the original canonical bytes,
		// including legacy number/string domains and WITHOUT an added LF.
		recordRef := ClipboardHierarchicalRef{Kind: "legacy-catalog-record", ObjectDigest: clipboardHierarchicalDigest("legacy-catalog-record", raw), ByteLength: int64(len(raw))}
		if e = objects.add(raw, recordRef); e != nil {
			return fail(e)
		}
		item := hierarchicalProvenanceItem{Format: clipboardHierarchicalFormat + "/provenance-item", Binding: seal.Binding, Purpose: "historical-copy-not-authority", RecordBytes: recordRef, Availability: choice.Availability}
		archiveRef, hasBytes := selected[r]
		if choice.Availability == "bytes-retained" {
			if !hasBytes {
				return fail(ErrClipboardHierarchicalOrigin)
			} // NEVER silently downgrade required bytes
			item.Archive = &archiveRef
			retained++
		} else if hasBytes {
			return fail(ErrClipboardHierarchicalOrigin)
		} // selected bytes must be represented honestly
		raw, ref, e := encodeHierarchicalOriginObject(item, "provenance-item")
		if e != nil {
			return fail(e)
		}
		if e = objects.add(raw, ref); e != nil {
			return fail(e)
		}
		points = append(points, ClipboardHierarchicalPoint{Key: ref.ObjectDigest, Value: ref})
	}
	// Every selected archive must occur in the exact catalog inventory and be
	// explicitly retained there. Never publish an origin that silently omits a
	// selected stage member, even if an older source reader allowed that shape.
	if retained != len(selected) {
		return fail(ErrClipboardHierarchicalOrigin)
	}
	// Catalog order is numeric revision; provenance point order is digest order.
	sort.Slice(points, func(i, j int) bool { return points[i].Key < points[j].Key })
	page := ClipboardHierarchicalPage{Binding: seal.Binding, Tree: "provenance", Points: points}
	raw, provenance, e := EncodeClipboardHierarchicalPage(page)
	if e != nil {
		return fail(e)
	}
	if e = objects.add(raw, provenance); e != nil {
		return fail(e)
	}
	copies := hierarchicalCopySet{clipboardHierarchicalFormat + "/copy-set", seal.Binding, hierarchicalCopySlot{"primary", seal.Copies[0]}, hierarchicalCopySlot{"replica", seal.Copies[1]}}
	raw, copyRef, e := encodeHierarchicalOriginObject(copies, "copy-set")
	if e != nil {
		return fail(e)
	}
	if e = objects.add(raw, copyRef); e != nil {
		return fail(e)
	}
	anchor := hierarchicalSourceAnchor{clipboardHierarchicalFormat + "/source-anchor", seal.Binding, "v10", seal.SourceCheckpoint, seal.SourceWitness, seal.SelectedHead, seal.Units, provenance}
	raw, anchorRef, e := encodeHierarchicalOriginObject(anchor, "source-anchor")
	if e != nil {
		return fail(e)
	}
	if e = objects.add(raw, anchorRef); e != nil {
		return fail(e)
	}
	return objects, anchorRef, copyRef, provenance, nil
}

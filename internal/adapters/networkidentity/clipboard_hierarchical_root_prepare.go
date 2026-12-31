package networkidentity

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/diskspace"
)

type ClipboardHierarchicalRootResult struct {
	Format               string                          `json:"format"`
	State                string                          `json:"state"`
	Root                 ClipboardHierarchicalRef        `json:"root"`
	Policy               ClipboardHierarchicalRef        `json:"policy"`
	SourceCheckpoint     string                          `json:"sourceCheckpoint"`
	WitnessRevision      int64                           `json:"witnessRevision,string"`
	Totals               ClipboardHierarchicalRootTotals `json:"totals"`
	Objects              int64                           `json:"objects,string"`
	ObjectBytesPerCopy   int64                           `json:"objectBytesPerCopy,string"`
	SourceReconciled     bool                            `json:"sourceReconciled"`
	GlobalIndexBijection bool                            `json:"globalIndexBijection"`
	BothCopiesVerified   bool                            `json:"bothCopiesVerified"`
	SourceUnchanged      bool                            `json:"sourceUnchanged"`
	ImportCommitted      bool                            `json:"importCommitted"`
	ResourceReservation  bool                            `json:"resourceReservation"`
}

// The completion is package-private and executes before the original source,
// witness, selected archive and both Root owners are released. A caller cannot
// persist or manufacture it as an admission certificate.
type hierarchicalRootCompletion func(context.Context, *fenceWitness, hierarchicalImportWitnessBefore, segmentAuthorityHead, hierarchicalStageSelection, ClipboardHierarchicalRoot, ClipboardHierarchicalRootResult) error

// The initial-root constructor is executable, but deliberately not an IMPORT
// commit. Q5/Q6 still own W1/S1, pending/current/outcome, recovery and startup.
// The receipt does not pretend diskspace.Require is a reservation or certify
// whole-process RSS. The fixed old import and metadata ceilings remain intact.
func PrepareClipboardHierarchicalRoot(ctx context.Context, root, required, expected, stagePin, originPin, rootPin string, stagePaths, originPaths, rootPaths [2]string, approval ClipboardHierarchicalOriginApproval, policy ClipboardHierarchicalRootPolicy) (result ClipboardHierarchicalRootResult, err error) {
	return prepareHierarchicalRootWithCompletion(ctx, root, required, expected, stagePin, originPin, rootPin, stagePaths, originPaths, rootPaths, approval, policy, nil)
}

func prepareHierarchicalRootWithCompletion(ctx context.Context, root, required, expected, stagePin, originPin, rootPin string, stagePaths, originPaths, rootPaths [2]string, approval ClipboardHierarchicalOriginApproval, policy ClipboardHierarchicalRootPolicy, completion hierarchicalRootCompletion) (result ClipboardHierarchicalRootResult, err error) {
	if !policy.valid() || !approval.valid() || approval.Binding != policy.Binding || approval.StageSeal != stagePin || !clipboardHierarchicalHex(originPin, 64, true) || rootPin != "" && !clipboardHierarchicalHex(rootPin, 64, true) {
		return result, ErrClipboardHierarchicalRoot
	}
	inventoryRaw, e := json.Marshal(approval)
	if e != nil {
		return result, e
	}
	policyRaw, policyRef, e := EncodeClipboardHierarchicalRootPolicy(policy)
	if e != nil {
		return result, e
	}
	input := append(inventoryRaw, '\n')
	input = append(input, policyRaw...)
	if _, _, e = DecodeClipboardHierarchicalRootInput(input); e != nil {
		return result, e
	}
	// Do not turn a huge decimal timeout into time.Duration overflow. Initial
	// preparation retains the existing stage's 120-second operation ceiling.
	seconds := policy.Caps.MaxOperationSeconds
	if seconds > 120 {
		seconds = 120
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	complete := func(ctx context.Context, stage *hierarchicalStageStore, seal hierarchicalStageSeal, w *fenceWitness, head segmentAuthorityHead, selection hierarchicalStageSelection) (err error) {
		if seal.Binding != approval.Binding || seal.SourceWitness.Revision != approval.WitnessRevision || seal.SourceWitness.State != "clean" {
			return ErrClipboardHierarchicalRoot
		}
		for operation, paths := range [][2]string{originPaths, rootPaths} {
			if e := hierarchicalStagePaths(root, w.path, head, paths); e != nil {
				return e
			}
			for _, protected := range [][2]string{stagePaths, originPaths} {
				if operation == 0 && protected == originPaths {
					continue
				}
				guard := head
				guard.Primary, guard.Replica = protected[0], protected[1]
				if e := hierarchicalStagePaths(root, w.path, guard, paths); e != nil {
					return e
				}
			}
		}
		objects, anchor, oldCopies, provenance, e := deriveHierarchicalOrigin(ctx, stage, seal, w, approval)
		if e != nil {
			return e
		}
		refs := make(map[ClipboardHierarchicalRef]bool, len(objects.raw))
		for ref := range objects.raw {
			refs[ref] = true
		}
		record := hierarchicalOriginSeal{Format: hierarchicalOriginFormat, Purpose: "import-origin-only", StageSeal: stagePin, ApprovalDigest: hierarchicalOriginDigest("approval", append(inventoryRaw, '\n')), Binding: seal.Binding, SourceCheckpoint: seal.SourceCheckpoint, SourceWitness: seal.SourceWitness, SourceAnchor: anchor, CopySet: oldCopies, Provenance: provenance, Objects: hierarchicalStageInventory(refs), ObjectBytes: objects.bytes}
		originRaw, originDigest, e := encodeHierarchicalOriginSeal(record)
		if e != nil || originDigest != originPin {
			return errors.Join(ErrClipboardHierarchicalRoot, e)
		}
		if e = persistHierarchicalOrigin(ctx, root, w.path, stage, seal.Copies, originPaths, record, originRaw, objects, true); e != nil {
			return e
		}
		if e = preflightHierarchicalRootResources(stage, seal, selection, policy, int64(len(objects.raw)-1), rootPaths); e != nil {
			return e
		}
		store, e := openHierarchicalRootStore(ctx, root, w.path, seal.Binding, rootPin, rootPaths, policy)
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, store.close(), ctx.Err()) }()
		// Copy original bytes, not reconstructed records. Existing stage and
		// origin controls are never extended or rewritten by this constructor.
		for _, ref := range seal.Objects {
			raw, e := hierarchicalStageObjectBytes(ctx, stage, ref)
			if e != nil {
				return e
			}
			if e = store.put(ctx, raw, ref); e != nil {
				return e
			}
		}
		for ref, raw := range objects.raw {
			if ref == oldCopies {
				continue // new physical roots have their own genuine copy IDs
			}
			if e = store.put(ctx, raw, ref); e != nil {
				return e
			}
		}
		copies := hierarchicalCopySet{clipboardHierarchicalFormat + "/copy-set", seal.Binding, hierarchicalCopySlot{"primary", store.identities[0].CopyID}, hierarchicalCopySlot{"replica", store.identities[1].CopyID}}
		raw, copyRef, e := encodeHierarchicalOriginObject(copies, "copy-set")
		if e != nil {
			return e
		}
		if e = store.put(ctx, raw, copyRef); e != nil {
			return e
		}
		if e = store.put(ctx, policyRaw, policyRef); e != nil {
			return e
		}
		points := make([]ClipboardHierarchicalPoint, 0, len(seal.Units))
		var rawBytes int64
		for i, ref := range seal.Units {
			var key [8]byte
			binary.BigEndian.PutUint64(key[:], uint64(i+1))
			points = append(points, ClipboardHierarchicalPoint{Key: hex.EncodeToString(key[:]), Value: ref})
			raw, e := store.readSide(ctx, ref, 0)
			if e != nil {
				return e
			}
			unit, e := DecodeClipboardHierarchicalUnit(raw, ref)
			if e != nil || unit.LegacyGeneration == nil || unit.LegacyGeneration.Source.Bytes > policy.Caps.MaxRawArchiveBytes-rawBytes {
				return errors.Join(ErrClipboardHierarchicalLimit, e)
			}
			rawBytes += unit.LegacyGeneration.Source.Bytes
		}
		raw, authority, e := EncodeClipboardHierarchicalPage(ClipboardHierarchicalPage{Binding: seal.Binding, Tree: "authority", Points: points})
		if e != nil {
			return e
		}
		if e = store.put(ctx, raw, authority); e != nil {
			return e
		}
		rootRef, value, e := func() (ref ClipboardHierarchicalRef, value ClipboardHierarchicalRoot, err error) {
			run, e := buildHierarchicalRootExpected(ctx, store.dirs[0].path, seal.Binding, selection.pair, head, 0)
			if e != nil {
				return ref, value, e
			}
			defer func() { err = errors.Join(err, run.close()) }()
			indexes, counts, e := writeHierarchicalRootIndexes(ctx, seal.Binding, run, store)
			if e != nil {
				return ref, value, e
			}
			var high int64
			for i := int64(0); i < run.count; i++ {
				key, _, e := run.read(ctx, i)
				if e != nil {
					return ref, value, e
				}
				if key[0] == 6 {
					n := binary.BigEndian.Uint64(key[1:9])
					if n > 1<<63-1 {
						return ref, value, ErrClipboardHierarchicalIntegrity
					}
					if int64(n) > high {
						high = int64(n)
					}
				}
			}
			totals, e := hierarchicalRootTotals(seal, counts, rawBytes, high, int64(len(approval.Inventory)))
			if e != nil || totals.UniqueRows > policy.Caps.MaxUniqueRows {
				return ref, value, errors.Join(ErrClipboardHierarchicalLimit, e)
			}
			value = ClipboardHierarchicalRoot{Format: clipboardHierarchicalFormat + "/root", Binding: seal.Binding, HistoryEpoch: 1, Origin: anchor, Copies: copyRef, Policy: policyRef, Authority: authority, Provenance: provenance, Indexes: hierarchicalRootIndexes(indexes), Totals: totals}
			raw, ref, e := EncodeClipboardHierarchicalRoot(value)
			if e != nil || rootPin != "" && ref.ObjectDigest != rootPin {
				return ref, value, errors.Join(ErrClipboardHierarchicalRoot, e)
			}
			return ref, value, store.put(ctx, raw, ref)
		}()
		if e != nil {
			return e
		}
		for side := range store.dirs {
			e = func() (err error) {
				graph, e := inspectHierarchicalRootGraph(ctx, store, side, rootRef, seal, anchor, int64(len(approval.Inventory)))
				if e != nil {
					return e
				}
				expectedSource, e := buildHierarchicalRootExpected(ctx, store.dirs[side].path, seal.Binding, selection.pair, head, 1-side)
				if e != nil {
					return e
				}
				defer func() { err = errors.Join(err, expectedSource.close()) }()
				expectedCandidate, e := buildHierarchicalRootCandidateExpected(ctx, graph)
				if e != nil {
					return e
				}
				defer func() { err = errors.Join(err, expectedCandidate.close()) }()
				_, _, e = verifyHierarchicalRootIndexes(ctx, graph, expectedSource, expectedCandidate, selection.pair, head)
				return e
			}()
			if e != nil {
				return e
			}
		}
		// F4: reuse the exact existing typed source ledger reconciliation,
		// including live/history exclusivity, cursor rules and SQLite outbox
		// watermark. The new graph has just proved a complete original-row
		// bijection with this same selected source, not merely equal totals.
		if e = selection.index.reconcile(ctx, selection.source); e != nil {
			return e
		}
		if e = checkHierarchicalRootResident(policy.Caps.MaxResidentBytes); e != nil {
			return e
		}
		if e = store.finish(ctx, seal.Binding, originPin, rootRef); e != nil {
			return e
		}
		state := "initial-root-built-and-verified-before-import"
		if rootPin != "" {
			state = "initial-root-reopened-and-verified-before-import"
		}
		result = ClipboardHierarchicalRootResult{Format: hierarchicalRootCandidateFormat, State: state, Root: rootRef, Policy: policyRef, SourceCheckpoint: seal.SourceCheckpoint, WitnessRevision: seal.SourceWitness.Revision, Totals: value.Totals, Objects: int64(len(store.objects)), ObjectBytesPerCopy: store.bytes, SourceReconciled: true, GlobalIndexBijection: true, BothCopiesVerified: true}
		if completion != nil {
			// Before any IMPORT preparation callback, pin the complete legacy
			// WB D0/R0/L0 under these same original owners. Private material
			// construction cannot install controls or alter retained history.
			before, e := captureHierarchicalImportWitnessBefore(ctx, w, result.SourceCheckpoint)
			if e != nil {
				return e
			}
			e = completion(ctx, w, before, head, selection, value, result)
			return errors.Join(e, before.verify(ctx, w))
		}
		return nil
	}
	_, err = selectedHistoryMaterialWithCompletion(ctx, root, required, expected, stagePin, stagePaths, complete)
	if err != nil {
		return ClipboardHierarchicalRootResult{}, errors.Join(ErrClipboardHierarchicalRoot, err)
	}
	result.SourceUnchanged = true // only after ALL source/member/close checks
	return result, nil
}

func preflightHierarchicalRootResources(stage *hierarchicalStageStore, seal hierarchicalStageSeal, selection hierarchicalStageSelection, p ClipboardHierarchicalRootPolicy, controlObjects int64, paths [2]string) error {
	c := p.Caps
	if e := checkHierarchicalRootResident(c.MaxResidentBytes); e != nil {
		return e
	}
	if len(seal.Units) == 0 || int64(len(seal.Units)) > c.MaxGenerations || c.MaxEpochs < 1 || c.MaxPhysicalBytesPerCopy <= hierarchicalStageSealLimit+4096 || c.MaxPhysicalBytesPerCopy > (1<<63-1-c.MaxScratchBytes)/2 {
		return ErrClipboardHierarchicalLimit
	}
	var rows, outbox int64
	for i, text := range seal.Counts {
		n, e := hierarchicalRootDecimal(text)
		if e != nil || n > segmentAppendTotalRows-rows {
			return ErrClipboardHierarchicalLimit
		}
		rows += n
		if i == 4 {
			outbox = n
		}
	}
	objects := int64(len(stage.objects)) + controlObjects + 4 + 7 // copy-set, policy, authority, Root; seven index-page roots
	for lane := 0; lane < 7; lane++ {
		text := seal.Counts[4]
		if lane < 5 {
			text = seal.Counts[lane]
		}
		n, e := hierarchicalRootDecimal(text)
		if e != nil {
			return e
		}
		shards := (n + streamingGenerationRows - 1) / streamingGenerationRows
		if shards == 0 {
			shards = 1
		}
		if shards > clipboardHierarchicalFanout {
			return ErrClipboardHierarchicalLimit
		}
		objects += shards
	}
	if rows > c.MaxUniqueRows || objects > c.MaxObjects || objects > hierarchicalStageObjectLimit {
		return ErrClipboardHierarchicalLimit
	}
	// Conservative scratch/descriptor accounting for the existing retained
	// selection, bounded parser indexes, <=2048-entry batches and two-way
	// authenticated merges. These estimates are NOT observed whole-process RSS
	// or an atomic reservation across unrelated installations.
	scratch, e := hierarchicalRootScratchBytes(rows, outbox)
	if e != nil {
		return e
	}
	members := selection.pair.memberCounts()
	if scratch > c.MaxScratchBytes || c.MaxScratchFiles < 2*streamingGenerationLevels+8 || c.MaxTaskFDs < members[0]+members[1]+2*streamingGenerationLevels+40 {
		return ErrClipboardHierarchicalLimit
	}
	needed := 2*c.MaxPhysicalBytesPerCopy + c.MaxScratchBytes
	for _, path := range paths {
		if e := diskspace.Require(filepath.Dir(path), needed, c.MinFreeBytes); e != nil {
			return e
		}
	}
	return nil
}

// The same conservative legacy-bounded retained scratch must also be counted
// by a same-lease IMPORT source prediction; the completion does not make the
// selected source index disappear. No Q4 reservation certificate is implied.
func hierarchicalRootScratchBytes(rows, outbox int64) (int64, error) {
	if rows < 0 || rows > segmentAppendTotalRows || outbox < 0 || outbox > rows {
		return 0, ErrClipboardHierarchicalLimit
	}
	slots := int64(2)
	for slots < 4*rows {
		slots *= 2
	}
	return 9*(rows+2*outbox)*runtimeDiskRecordBytes + 2*slots*segmentIndexSlotBytes + (2 << 20), nil
}

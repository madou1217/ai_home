package networkidentity

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/diskspace"
)

type ClipboardHierarchicalImportSourcePrediction struct {
	State                               string                            `json:"state"`
	OpID                                string                            `json:"opID"`
	ProposedOpSeq                       int64                             `json:"proposedOpSeq,string"`
	Before                              wire.BackupCheckpoint             `json:"before"`
	After                               wire.BackupCheckpoint             `json:"after"`
	SourceBinding                       hierarchicalImportArchiveBinding  `json:"sourceBinding"`
	SourceBindingSchemaRef              string                            `json:"sourceBindingSchemaRef"`
	RetainedDataDigest                  string                            `json:"retainedDataDigest"`
	Root                                ClipboardHierarchicalRef          `json:"root"`
	PredictionDirectory                 string                            `json:"predictionDirectory"`
	SourceUnchanged                     bool                              `json:"sourceUnchanged"`
	OriginalTypedRowsAndSchemaPreserved bool                              `json:"originalTypedRowsAndSchemaPreserved"`
	CurrentLegacySelectorRefusedS1      bool                              `json:"currentLegacySelectorRefusedS1"`
	MailboxBytesUnchanged               bool                              `json:"mailboxBytesUnchanged"`
	LiveSourceOrWitnessMutated          bool                              `json:"liveSourceOrWitnessMutated"`
	ImportCommitted                     bool                              `json:"importCommitted"`
	OwnedBundle                         *hierarchicalImportBundleEvidence `json:"ownedBundle"`
}

// The first IMPORT cannot reach I_PREP without an actual exact private A. This
// formal entry composes Root verification and the fixed source SQL transaction
// under the SAME original leases; it does not install W1, allocate a durable
// witness op sequence, register a writable layout or publish authority.
func PredictClipboardHierarchicalImportSource(ctx context.Context, root, required, expected, stagePin, originPin, rootPin, opID string, stagePaths, originPaths, rootPaths [2]string, predictionPath string, approval ClipboardHierarchicalOriginApproval, policy ClipboardHierarchicalRootPolicy) (result ClipboardHierarchicalImportSourcePrediction, err error) {
	if !hierarchicalStageUUID(opID) || !clipboardHierarchicalHex(rootPin, 64, true) {
		return result, ErrClipboardHierarchicalImportSource
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	var prediction *hierarchicalImportPrediction
	defer func() {
		err = errors.Join(err, prediction.close(), ctx.Err())
		if err != nil {
			result = ClipboardHierarchicalImportSourcePrediction{}
		}
	}()
	complete := func(ctx context.Context, w *fenceWitness, witnessBefore hierarchicalImportWitnessBefore, head segmentAuthorityHead, selection hierarchicalStageSelection, value ClipboardHierarchicalRoot, verified ClipboardHierarchicalRootResult) error {
		if value.HistoryEpoch != 1 || value.Previous != nil || verified.Root.ObjectDigest != rootPin || w.record.State != "clean" {
			return ErrClipboardHierarchicalImportSource
		}
		if e := hierarchicalImportPredictionPath(root, w.path, predictionPath, head, stagePaths, originPaths, rootPaths); e != nil {
			return e
		}
		before, e := compactionCheckpoint(ctx, root, selection.info, selection.lease, selection.source)
		if e != nil || before.Digest != expected {
			return ErrClipboardHierarchicalImportSource
		}
		// Private B/A + rollback journal + metadata share the already explicit task
		// scratch budget. Bundle file backing does not grant global Q4 admission.
		outbox, e := hierarchicalRootDecimal(value.Totals.Counts[4])
		if e != nil {
			return e
		}
		rootScratch, e := hierarchicalRootScratchBytes(value.Totals.UniqueRows, outbox)
		if e != nil || rootScratch > policy.Caps.MaxScratchBytes {
			return ErrClipboardHierarchicalLimit
		}
		members := selection.pair.memberCounts()
		if policy.Caps.MaxScratchFiles < 2*streamingGenerationLevels+24 || policy.Caps.MaxTaskFDs < members[0]+members[1]+2*streamingGenerationLevels+68 {
			return ErrClipboardHierarchicalLimit
		}
		budget := policy.Caps.MaxScratchBytes - rootScratch
		if budget < 1<<20 || before.IdentityBytes < 100 || before.IdentityBytes > compactionIdentityLimit || before.MailboxBytes < 0 || before.MailboxBytes > compactionCombinedLimit-before.IdentityBytes || before.IdentityBytes+before.MailboxBytes > (budget-(1<<20))/4 {
			return ErrClipboardHierarchicalLimit
		}
		imageLimit, e := hierarchicalImportBundleImageLimit(witnessBefore, before, budget)
		if e != nil {
			return e
		}
		if e = diskspace.Require(filepath.Dir(predictionPath), budget, policy.Caps.MinFreeBytes); e != nil {
			return e
		}
		target := hierarchicalImportSourceBinding{Archive: hierarchicalImportArchiveBinding{Format: clipboardHierarchicalFormat + "/witness-binding", Binding: approval.Binding, HistoryEpoch: 1, Root: verified.Root, Copies: value.Copies, Policy: verified.Policy}, OpID: opID, OpSeq: 1}
		if !target.valid() {
			return ErrClipboardHierarchicalImportSource
		}
		prediction = &hierarchicalImportPrediction{}
		prediction.dir, e = hierarchicalStageCreateRoot(predictionPath)
		if e != nil {
			return e
		}
		e = captureHierarchicalImportBundle(ctx, prediction, root, opID, selection.source, w, witnessBefore, before, budget, imageLimit)
		if e != nil {
			return e
		}
		logicalBefore, e := hierarchicalImportHistoryDigest(ctx, prediction.before.file, false)
		if e != nil {
			return e
		}
		if e = writeHierarchicalImportSource(ctx, prediction.after, target, imageLimit); e != nil {
			return e
		}
		prediction.after.after = true
		if e = syncWitnessDirectory(prediction.after.dir.path); e != nil {
			return e
		}
		if e = inspectHierarchicalImportSource(ctx, prediction.after.file, target); e != nil {
			return e
		}
		logicalAfter, e := hierarchicalImportHistoryDigest(ctx, prediction.after.file, true)
		if e != nil || logicalAfter != logicalBefore {
			return ErrClipboardHierarchicalImportSource
		}
		after, e := prediction.after.checkpoint(ctx)
		if e != nil || after.Version != before.Version || after.Digest == before.Digest || after.IdentityBytes > imageLimit || after.MailboxPresent != before.MailboxPresent || after.MailboxBytes != before.MailboxBytes {
			return ErrClipboardHierarchicalImportSource
		}
		if e = equalHierarchicalImportMailbox(ctx, prediction.before, prediction.after, before); e != nil {
			return e
		}
		// B must also remain exact throughout the private SQL operation.
		retained, e := prediction.before.checkpoint(ctx)
		if e != nil || retained != before {
			return ErrClipboardHierarchicalImportSource
		}
		checked, e := compactionCheckpoint(ctx, root, selection.info, selection.lease, selection.source)
		if e != nil || checked != before {
			return ErrClipboardHierarchicalImportSource
		}
		if e = checkHierarchicalRootResident(policy.Caps.MaxResidentBytes); e != nil {
			return e
		}
		bundleEvidence, e := prediction.bundle.seal(ctx, w, before, after, target)
		if e != nil {
			return e
		}
		result = ClipboardHierarchicalImportSourcePrediction{OwnedBundle: bundleEvidence, State: "first-import-source-S1-predicted-on-private-images", OpID: opID, ProposedOpSeq: 1, Before: before, After: after, SourceBinding: target.Archive, SourceBindingSchemaRef: hierarchicalImportBindingSchemaRef(), RetainedDataDigest: hex.EncodeToString(logicalAfter[:]), Root: verified.Root, PredictionDirectory: predictionPath, OriginalTypedRowsAndSchemaPreserved: true, CurrentLegacySelectorRefusedS1: true, MailboxBytesUnchanged: true}
		return nil
	}
	verified, e := prepareHierarchicalRootWithCompletion(ctx, root, required, expected, stagePin, originPin, rootPin, stagePaths, originPaths, rootPaths, approval, policy, complete)
	if e != nil || !verified.SourceUnchanged {
		return ClipboardHierarchicalImportSourcePrediction{}, errors.Join(ErrClipboardHierarchicalImportSource, e)
	}
	result.SourceUnchanged = true
	raw, e := json.Marshal(result)
	raw = append(raw, '\n')
	if e != nil || len(raw) > hierarchicalStageSealLimit {
		return ClipboardHierarchicalImportSourcePrediction{}, ErrClipboardHierarchicalImportSource
	}
	if e = prediction.dir.validate(); e != nil {
		return ClipboardHierarchicalImportSourcePrediction{}, e
	}
	if e = prediction.bundle.writeResult(ctx, raw); e != nil {
		return ClipboardHierarchicalImportSourcePrediction{}, e
	}
	if e = prediction.dir.lease.Sync(); e != nil {
		return ClipboardHierarchicalImportSourcePrediction{}, e
	}
	return result, nil
}

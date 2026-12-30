package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Mapping receipts expose exact refs/commitments, never legacy row payloads,
// head paths or keys. They are NOT a root, import plan or writable layout.
type ClipboardHierarchicalLegacyMapping struct {
	Generation       int64                    `json:"generation,string"`
	LegacyRevision   int64                    `json:"legacyRevision,string"`
	LegacyCommitment string                   `json:"legacyCommitment"`
	Archive          ClipboardHierarchicalRef `json:"archive"`
	Unit             ClipboardHierarchicalRef `json:"unit"`
	Manifest         ClipboardHierarchicalRef `json:"manifest"`
	Parts            ClipboardHierarchicalRef `json:"parts"`
}

type ClipboardHierarchicalAuthorityAudit struct {
	Format             string                               `json:"format"`
	SourceCheckpoint   string                               `json:"sourceCheckpoint"`
	SelectedHeadDigest string                               `json:"selectedHeadDigest"`
	SelectedCommitment string                               `json:"selectedCommitment"`
	Mappings           []ClipboardHierarchicalLegacyMapping `json:"mappings"`
	Counts             [5]int64                             `json:"counts"`
	SourceReconciled   bool                                 `json:"sourceReconciled"`
	Complete           bool                                 `json:"complete"`
	AuthorityAdmission bool                                 `json:"authorityAdmission"`
}

// AuditSelectedHistoryLeaves selects ONLY the exact currently bound v10 head.
// Selection, global history validation and live-ledger reconciliation delegate
// to existing maintenance code. New objects remain derived operation bytes:
// no new DDL, required-feature flag, witness transition or source publication.
func AuditSelectedHistoryLeaves(ctx context.Context, root, required, expected string) (result ClipboardHierarchicalAuthorityAudit, err error) {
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
		if e != nil || before.Digest != expected || before.Digest != w.record.Digest {
			return ErrHistorySegments
		}
		head, _, pair, index, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, false)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, index.closeRuntimeDisk(), pair.close(), ctx.Err()) }()
		if e = index.reconcile(ctx, source); e != nil {
			return e
		}
		log, e := head.generations()
		if e != nil {
			return e
		}
		if len(log)+1 > segmentAppendGenerationLimit {
			return ErrClipboardHierarchicalLimit
		}
		rawHead, e := json.Marshal(head)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(rawHead)
		report := ClipboardHierarchicalAuthorityAudit{Format: "aih-clipboard-selected-history-leaves-audit/1", SourceCheckpoint: expected, SelectedHeadDigest: hex.EncodeToString(sum[:]), SelectedCommitment: head.target().Digest, Mappings: make([]ClipboardHierarchicalLegacyMapping, 0, len(log)+1)}
		seen := make(map[ClipboardHierarchicalRef]struct{}, len(log)+1)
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
			a, g, e := deriveHierarchicalLegacyArchive(ctx, p, 0, w.binding, commitment, predecessor)
			if e != nil {
				return e
			}
			b, other, e := deriveHierarchicalLegacyArchive(ctx, p, 1, w.binding, commitment, predecessor)
			if e != nil {
				return e
			}
			if a != b || g != other || i > 0 && g != log[i-1] {
				return ErrClipboardHierarchicalIntegrity
			}
			_, archive, e := EncodeClipboardHierarchicalArchive(a)
			if e != nil {
				return e
			}
			if _, duplicate := seen[archive]; duplicate {
				return ErrClipboardHierarchicalIntegrity
			}
			seen[archive] = struct{}{}
			unit := ClipboardHierarchicalUnit{Format: clipboardHierarchicalFormat + "/unit", Binding: w.binding, Generation: int64(i + 1), Epoch: 1, Previous: previous, Archive: archive, Origin: "selected-v10", LegacyGeneration: &g}
			raw, ref, e := EncodeClipboardHierarchicalUnit(unit)
			if e != nil {
				return e
			}
			decoded, e := DecodeClipboardHierarchicalUnit(raw, ref)
			if e != nil || decoded.LegacyGeneration == nil || *decoded.LegacyGeneration != g || decoded.Archive != archive || decoded.Binding != a.Binding {
				return ErrClipboardHierarchicalIntegrity
			}
			report.Mappings = append(report.Mappings, ClipboardHierarchicalLegacyMapping{int64(i + 1), g.Source.Revision, g.Digest, archive, ref, a.Manifest, a.Parts})
			prior := ref
			previous = &prior
			for kind, n := range g.Source.Counts {
				report.Counts[kind] += n
			}
		}
		if index.history.disk == nil || report.Counts != index.history.disk.counts {
			return ErrClipboardHierarchicalIntegrity
		}
		if e = pair.validatePinned(ctx); e != nil {
			return e
		}
		checked, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || checked != before {
			return ErrHistorySegments
		}
		if e = checkSegmentMaintenanceHead(ctx, w.witnessOwner, head); e != nil {
			return e
		}
		report.SourceReconciled = true
		report.Complete = true
		result = report
		return nil
	})
	if err != nil {
		return ClipboardHierarchicalAuthorityAudit{}, err
	}
	return result, nil
}

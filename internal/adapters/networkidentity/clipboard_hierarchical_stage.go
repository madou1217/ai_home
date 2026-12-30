package networkidentity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrClipboardHierarchicalStage = errors.New("clipboard_hierarchical_stage_refused: material only; source authority unchanged; retain partial roots")

// Success describes only durable preparation/reverification of the selected
// legacy material. A seal is never a root selection/freshness credential.
// Index/provenance completeness, Q3/Q4 and Q5/Q6 admission remain separate.
type ClipboardHierarchicalStageResult struct {
	Format             string                   `json:"format"`
	State              string                   `json:"state"`
	StageID            string                   `json:"stageID"`
	SealDigest         string                   `json:"sealDigest"`
	SourceCheckpoint   string                   `json:"sourceCheckpoint"`
	WitnessRevision    int64                    `json:"witnessRevision,string"`
	SelectedHead       ClipboardHierarchicalRef `json:"selectedHead"`
	Copies             [2]string                `json:"copies"`
	Units              int                      `json:"units"`
	Objects            int                      `json:"objects"`
	ObjectBytesPerCopy int64                    `json:"objectBytesPerCopy,string"`
	SourceUnchanged    bool                     `json:"sourceUnchanged"`
	AuthorityAdmission bool                     `json:"authorityAdmission"`
}

// StageSelectedHistoryMaterial creates exactly two NEW private roots. Nothing
// in the old installation, witness, archive catalog or authority is modified.
// Cancellation/unknown write/close keeps partial targets; there is no retry,
// overwrite, cleanup, ordinary-startup fallback or source schema preparation.
func StageSelectedHistoryMaterial(ctx context.Context, root, required, expected, primary, replica string) (ClipboardHierarchicalStageResult, error) {
	return selectedHistoryMaterial(ctx, root, required, expected, "", [2]string{primary, replica})
}

// VerifyStagedHistoryMaterial reopens caller-pinned material AND reselects the
// exact live legacy authority under its original maintenance leases. Matching
// self-reported hashes alone cannot admit a stale or different source branch.
func VerifyStagedHistoryMaterial(ctx context.Context, root, required, expected, sealDigest, primary, replica string) (ClipboardHierarchicalStageResult, error) {
	if !clipboardHierarchicalHex(sealDigest, 64, true) {
		return ClipboardHierarchicalStageResult{}, ErrClipboardHierarchicalStage
	}
	return selectedHistoryMaterial(ctx, root, required, expected, sealDigest, [2]string{primary, replica})
}

// Reuse the exact already-leased source and selected index. This is an
// operation-local capability, not a persistent admission certificate.
type hierarchicalStageSelection struct {
	pair   *segmentAuthorityPair
	index  *receiptIndex
	source *os.File
	info   os.FileInfo
	lease  *os.File
}

type hierarchicalStageCompletion func(context.Context, *hierarchicalStageStore, hierarchicalStageSeal, *fenceWitness, segmentAuthorityHead, hierarchicalStageSelection) error

func selectedHistoryMaterial(ctx context.Context, root, required, expected, sealDigest string, paths [2]string) (ClipboardHierarchicalStageResult, error) {
	return selectedHistoryMaterialWithCompletion(ctx, root, required, expected, sealDigest, paths, nil)
}

func selectedHistoryMaterialWithCompletion(ctx context.Context, root, required, expected, sealDigest string, paths [2]string, complete hierarchicalStageCompletion) (result ClipboardHierarchicalStageResult, err error) {
	if !wire.ValidBackupDigest(expected) {
		return result, ErrClipboardHierarchicalStage
	}
	// A preparation bound, not an executable full-root Q4 policy.
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	err = withSchemaFenceWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *fenceWitness) (e error) {
		source, e := openFenceImage(root)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close(), ctx.Err()) }()
		before, e := compactionCheckpoint(ctx, root, info, lease, source)
		if e != nil || before.Digest != expected || w.record.Digest != expected {
			return ErrClipboardHierarchicalStage
		}
		head, _, pair, index, e := openSegmentMaintenance(ctx, root, w.witnessOwner, source, false)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, index.closeRuntimeDisk(), pair.close()) }()
		if e = index.reconcile(ctx, source); e != nil {
			return e
		}
		if index.history.disk == nil {
			return ErrClipboardHierarchicalStage
		}
		if e = hierarchicalStagePaths(root, w.path, head, paths); e != nil {
			return e
		}
		store := &hierarchicalStageStore{objects: make(map[ClipboardHierarchicalRef]bool)}
		defer func() { e = errors.Join(e, store.close()) }()
		seal := hierarchicalStageSeal{Format: hierarchicalStageFormat, Purpose: "import-material-only", Binding: w.binding, SourceCheckpoint: expected, SourceWitness: hierarchicalStageWitness{w.record.Revision, w.record.State, w.record.Digest}}
		var original []byte
		if sealDigest == "" {
			stageID, e := uuid.NewRandom()
			if e != nil {
				return e
			}
			seal.StageID = stageID.String()
			for side := range store.dirs {
				id, e := uuid.NewRandom()
				if e != nil {
					return e
				}
				seal.Copies[side] = id.String()
				d, e := hierarchicalStageCreateRoot(paths[side])
				if e != nil {
					return e
				}
				store.dirs[side] = d
				identity, e := json.Marshal(seal.identity(side))
				if e != nil {
					return e
				}
				if e = hierarchicalStageWrite(ctx, d.lease, nil, hierarchicalStageIdentityName, append(identity, '\n')); e != nil {
					return e
				}
			}
		} else {
			for side := range store.dirs {
				d, e := openArchiveDirectory(root, w.path, paths[side])
				if e != nil {
					return e
				}
				store.dirs[side] = d
				raw, e := hierarchicalStageRead(ctx, d.lease, nil, hierarchicalStageSealName, hierarchicalStageSealLimit)
				if e != nil {
					return e
				}
				actual, e := decodeHierarchicalStageSeal(raw, sealDigest)
				if e != nil || actual.Binding != seal.Binding || actual.SourceCheckpoint != expected || actual.SourceWitness != seal.SourceWitness || side > 0 && !bytes.Equal(raw, original) {
					return errors.Join(ErrClipboardHierarchicalStage, e)
				}
				original, seal = raw, actual
			}
			store.want = make(map[ClipboardHierarchicalRef]bool, len(seal.Objects))
			for _, ref := range seal.Objects {
				store.want[ref] = true
			}
		}
		if os.SameFile(store.dirs[0].info, store.dirs[1].info) {
			return ErrClipboardHierarchicalStage
		}
		if e = store.materialize(ctx, w.binding, head, pair, index.history.disk.counts, &seal); e != nil {
			return e
		}
		raw, digest, e := encodeHierarchicalStageSeal(seal)
		if e != nil || sealDigest != "" && (!bytes.Equal(raw, original) || digest != sealDigest) {
			return errors.Join(ErrClipboardHierarchicalStage, e)
		}
		checkSource := func() error {
			if e := pair.validatePinned(ctx); e != nil {
				return e
			}
			checked, e := compactionCheckpoint(ctx, root, info, lease, source)
			if e != nil || checked != before {
				return ErrClipboardHierarchicalStage
			}
			return checkSegmentMaintenanceHead(ctx, w.witnessOwner, head)
		}
		if e = checkSource(); e != nil {
			return e
		}
		if e = errors.Join(store.checkTree(ctx, seal, sealDigest != ""), store.checkPayloads(ctx, seal)); e != nil {
			return e
		}
		if sealDigest == "" {
			for _, d := range store.dirs {
				if e = hierarchicalStageWrite(ctx, d.lease, nil, hierarchicalStageSealName, raw); e != nil {
					return e
				}
			}
		}
		for _, d := range store.dirs {
			stored, e := hierarchicalStageRead(ctx, d.lease, nil, hierarchicalStageSealName, hierarchicalStageSealLimit)
			if e != nil || !bytes.Equal(stored, raw) {
				return errors.Join(ErrClipboardHierarchicalStage, e)
			}
		}
		if e = errors.Join(store.checkTree(ctx, seal, true), store.checkPayloads(ctx, seal), checkSource()); e != nil {
			return e
		}
		if complete != nil {
			if sealDigest == "" {
				return ErrClipboardHierarchicalStage
			}
			if e = complete(ctx, store, seal, w, head, hierarchicalStageSelection{pair: pair, index: index, source: source, info: info, lease: lease}); e != nil {
				return e
			}
			// No delegate may substitute its own freshness/selection claim.
			// Recheck the unchanged staged bytes and source after its close.
			if e = errors.Join(store.checkTree(ctx, seal, true), store.checkPayloads(ctx, seal), checkSource()); e != nil {
				return e
			}
		}
		state := "prepared"
		if sealDigest != "" {
			state = "verified-current-selection"
		}
		result = ClipboardHierarchicalStageResult{Format: hierarchicalStageFormat, State: state, StageID: seal.StageID, SealDigest: digest, SourceCheckpoint: expected, WitnessRevision: w.record.Revision, SelectedHead: seal.SelectedHead, Copies: seal.Copies, Units: len(seal.Units), Objects: len(seal.Objects), ObjectBytesPerCopy: seal.ObjectBytes, SourceUnchanged: true}
		return nil
	})
	if err != nil {
		return ClipboardHierarchicalStageResult{}, errors.Join(ErrClipboardHierarchicalStage, err)
	}
	return result, nil
}

// Resolve the intended parents before creating anything, prohibit all source,
// witness and old-authority ancestry, and use canonical private parents. Child
// opens/creates then use retained dirfds rather than trusting joined paths.
func hierarchicalStagePaths(root, witness string, head segmentAuthorityHead, paths [2]string) error {
	related := func(a, b string) bool {
		rel, e := filepath.Rel(a, b)
		return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	}
	protected := []string{filepath.Dir(root), witness, head.Primary, head.Replica, head.OldDirectory, head.OldReplica}
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.TrimSpace(path) != path || strings.ContainsAny(path, "\x00\r\n") {
			return ErrClipboardHierarchicalStage
		}
		parent := filepath.Dir(path)
		canonical, e := filepath.EvalSymlinks(parent)
		if e != nil || canonical != parent {
			return ErrClipboardHierarchicalStage
		}
		for _, p := range protected {
			if related(path, p) || related(p, path) {
				return ErrClipboardHierarchicalStage
			}
			// Catch physical/case aliases of a protected ancestor as well.
			pinfo, e := os.Stat(p)
			if errors.Is(e, os.ErrNotExist) {
				continue // legacy monolith may legitimately be absent in v10
			}
			if e != nil {
				return e
			}
			for child := parent; ; child = filepath.Dir(child) {
				info, e := os.Stat(child)
				if e != nil || os.SameFile(info, pinfo) {
					return ErrClipboardHierarchicalStage
				}
				if filepath.Dir(child) == child {
					break
				}
			}
		}
	}
	if related(paths[0], paths[1]) || related(paths[1], paths[0]) {
		return ErrClipboardHierarchicalStage
	}
	return nil
}

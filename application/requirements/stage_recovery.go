package requirements

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"
)

// ErrStageEvidenceUnavailable is safe to retain in an async receipt. It does
// not imply that any work failed or that the operation should be replayed.
var ErrStageEvidenceUnavailable = fmt.Errorf("%w: 未能读取完整的阶段核对记录，继续保留工作区，请核查本机服务，勿重复提交", ErrUnavailable)

// A failed save may have crossed the commit boundary. Never tell the user
// the old state is intact or suggest submitting the same decision again.
var ErrStageRecoverySave = fmt.Errorf("%w: 纠偏保存结果未确认，请刷新原阶段记录核对，勿重复提交", ErrUnavailable)

// Only apply to storage and checkpoint operations. Even wrapped domain
// errors may contain SQL diagnostics, another card's ID or working paths.
func recoveryReadError(err error) error {
	for _, kind := range []error{ErrNotFound, ErrInvalid, ErrConflict} {
		if errors.Is(err, kind) {
			return kind
		}
	}
	return ErrStageEvidenceUnavailable
}

// A failed shell can still have changed external state. Neither the provider's
// exit code nor a clean Git tree is a substitute for this operator decision.
type StageRecoveryInput struct {
	ExpectedEventID          string `json:"expectedEventId"`
	ExpectedTreeSHA          string `json:"expectedTreeSha"`
	ExpectedProjectionDigest string `json:"expectedProjectionDigest,omitempty"`
	EffectsReviewed          bool   `json:"effectsReviewed"`
}

// A missing timeline suffix is not a set of failed commands. Keep the two
// forms of evidence mutually exclusive, including on older records.
type ProjectionRecovery struct {
	NativeCommands  int    `json:"nativeCommands"`
	MissingCommands int    `json:"missingCommands"`
	NativeCalls     int    `json:"nativeCalls"`
	CompletedAt     int64  `json:"completedAt"`
	Digest          string `json:"digest"`
}

// Do not reuse the all-success Projection field. An old client cannot
// safely describe the terminal writes, nonzero exits or failed hook.
type InteractiveRecovery struct {
	ProjectionRecovery
	TerminalWrites int `json:"terminalWrites"`
	NonzeroExits   int `json:"nonzeroExits"`
	FailedHooks    int `json:"failedHooks"`
}

// An older reader describes Projection as all-success. A non-interactive
// continuation with failed commands must never be projected into that field.
type MixedExitRecovery struct {
	ProjectionRecovery
	NonzeroExits int `json:"nonzeroExits"`
}

// A first Do attempt that lost its timeline to a write failure can finish
// natively after the hold with failed probe commands and without a prior turn.
type DoCompletionRecovery struct {
	ProjectionRecovery
	NonzeroExits int `json:"nonzeroExits"`
}

// A run lost to a server restart has no native terminal proof. Recovery is
// only allowed when the whole workspace tree is still identical to the input
// boundary; external effects remain an explicit operator decision.
type LostRunRecovery struct{}

// RuntimeAbortRecovery records a runtime-owned failure (not a model verdict)
// that left the native turn aborted. The native provider context and the
// quiescent thread are verified separately; this is never acceptance evidence.
type RuntimeAbortRecovery struct {
	UnresolvedCommands int `json:"unresolvedCommands"`
}

type StageRecoveryEvidence struct {
	RuntimeAbort   *RuntimeAbortRecovery `json:"runtimeAbort,omitempty"`
	MixedExit      *MixedExitRecovery    `json:"mixedExit,omitempty"`
	Interactive    *InteractiveRecovery  `json:"interactive,omitempty"`
	DoCompletion   *DoCompletionRecovery `json:"doCompletion,omitempty"`
	LostRun        *LostRunRecovery      `json:"lostRun,omitempty"`
	DiscardedPlan  *DiscardedPlan        `json:"discardedPlan,omitempty"`
	FailedCommands int                   `json:"failedCommands"`
	Projection     *ProjectionRecovery   `json:"projection,omitempty"`
}

type StageRecovery struct {
	StageRecoveryEvidence
	NativeTurnID    string `json:"nativeTurnId"`
	TreeSHA         string `json:"treeSha"`
	EffectsReviewed bool   `json:"effectsReviewed"`
	At              int64  `json:"at"`
}

type heldStageVerifier interface {
	VerifyHeldStage(context.Context, Requirement, StageRun) (string, StageRecoveryEvidence, error)
}

type StageRecoveryPreview struct {
	StageRecoveryEvidence
	EventID      string `json:"eventId"`
	TreeSHA      string `json:"treeSha"`
	ChangedFiles int    `json:"changedFiles"`
}

type recoveryFreezer interface {
	InspectRecoveryTree(ctx context.Context, item Requirement, input string) (tree string, changes int, err error)
	FreezeRecoveryBoundary(ctx context.Context, item Requirement, parent, expectedTree string) (ReviewSnapshot, error)
}

// SupportsStageProjectionRecovery describes the running adapters, not the
// eligibility of a particular hold. Never open a checkout or a native session
// to decide what a GET can advertise. Older failure-only verifiers do not opt in.
func (s *Service) SupportsStageProjectionRecovery() bool {
	verifier, ok := s.stageRuntime.(interface {
		heldStageVerifier
		SupportsProjectionRecovery() bool
	})
	if !ok || !verifier.SupportsProjectionRecovery() {
		return false
	}
	checkpoints, ok := s.submitter.(interface {
		recoveryFreezer
		WorkspaceVerifier
		SupportsRecoveryCheckpoints() bool
	})
	return ok && checkpoints.SupportsRecoveryCheckpoints()
}

var recoveryTree = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// Even parallel cards cannot share the mutable tree being reconciled.
func (s *Service) checkRecoveryWorkspace(ctx context.Context, item Requirement, r StageRun) error {
	all, err := s.store.ListRequirements(ctx)
	if err != nil {
		return recoveryReadError(err)
	}
	latest := latestReviewedWorkspaceVersion(all, item.WorkspacePath)
	if latest == nil && r.InputBoundaryParent != "" && !publishedRecoveryInput(item, r) || latest != nil && latest.CommitSHA != r.InputBoundaryParent {
		return fmt.Errorf("%w: 工作区验收基线不匹配", ErrConflict)
	}
	for _, other := range all {
		if other.ID != item.ID && other.WorkspacePath == item.WorkspacePath && other.reservesWorkspace() {
			return fmt.Errorf("%w: 仍有其他需求持有该工作区", ErrConflict)
		}
	}
	return nil
}

func (s *Service) verifyRecovery(ctx context.Context, item Requirement, old StageRun, eventID string) (string, StageRecoveryEvidence, recoveryBase, error) {
	var empty StageRecoveryEvidence
	proof := old.Unconfirmed
	planLostUnanchored := unanchoredPlanLostRun(old)
	// A read-only Plan interrupted mid-turn before producing an accepted summary is discarded
	// and re-planned from its exact unchanged input checkpoint, never resumed or adopted.
	planInterruptedHold := proof != nil && proof.Kind == "turn.interrupted" && old.Stage == "plan" &&
		old.Observed != nil && old.Observed.Sandbox == "readOnly" && old.Observed.ApprovalPolicy == "never" &&
		old.Observed.NetworkAccess != nil && !*old.Observed.NetworkAccess
	kindAllowed := proof != nil && (proof.Kind == "turn.failed" ||
		(proof.Kind == "run.lost" && (old.Stage == "do" || planLostUnanchored)) ||
		(proof.Kind == "turn.interrupted" && (old.Stage == "do" || planInterruptedHold)))
	if item.Status != StatusWaiting || item.WorkspaceKind != WorkspaceKindLocal || item.WorkspacePath == "" || item.Workflow == nil || item.ReviewSnapshot != nil || item.Publication != nil ||
		old.Status != StageOutcomeUnknown || old.ControlIntent != "" || old.Recovery != nil || old.BoundarySHA != "" || old.CandidateSHA != "" || old.InputBoundarySHA == "" ||
		old.SessionID == "" || old.TurnID == "" || (old.NativeThreadID == "" && !planLostUnanchored) || len(old.Subagents) != 0 ||
		!kindAllowed || proof.EventID == "" || proof.EventID != eventID || proof.NativeThreadID != old.NativeThreadID {
		return "", empty, recoveryBase{}, fmt.Errorf("%w: 未确认结果不符合失败核对条件", ErrConflict)
	}
	if old.Stage == "do" {
		if old.SessionID != item.SessionID || old.TurnID != item.TurnID {
			return "", empty, recoveryBase{}, ErrConflict
		}
	} else if !eligiblePlanDiscardHold(item, old) || !s.SupportsPlanRecovery() {
		return "", empty, recoveryBase{}, ErrConflict
	}
	verifier, ok := s.stageRuntime.(heldStageVerifier)
	if !ok {
		return "", empty, recoveryBase{}, ErrUnavailable
	}
	if err := s.checkRecoveryWorkspace(ctx, item, old); err != nil {
		return "", empty, recoveryBase{}, err
	}
	base, err := s.recoveryBase(ctx, item, old)
	if err != nil {
		return "", empty, recoveryBase{}, err
	}
	native, evidence, err := verifier.VerifyHeldStage(ctx, item, old)
	if err != nil {
		return "", empty, recoveryBase{}, err
	}
	if proof.Kind == "run.lost" || evidence.LostRun != nil {
		if (native == "" && !planLostUnanchored) || old.Stage != "do" && old.Stage != "plan" || evidence.LostRun == nil || evidence.RuntimeAbort != nil || evidence.Projection != nil || evidence.Interactive != nil ||
			evidence.MixedExit != nil || evidence.DoCompletion != nil || evidence.DiscardedPlan != nil || evidence.FailedCommands != 0 {
			return "", empty, recoveryBase{}, ErrConflict
		}
		return native, evidence, base, nil
	}
	if a := evidence.RuntimeAbort; a != nil {
		if native == "" || old.Stage != "do" || proof.Kind != "turn.failed" || evidence.Projection != nil || evidence.Interactive != nil ||
			evidence.MixedExit != nil || evidence.DoCompletion != nil || evidence.LostRun != nil || evidence.DiscardedPlan != nil || evidence.FailedCommands != 0 ||
			a.UnresolvedCommands < 0 || a.UnresolvedCommands > 32768 {
			return "", empty, recoveryBase{}, ErrConflict
		}
		return native, evidence, base, nil
	}
	p := evidence.Projection
	if old.Stage == "plan" {
		if native == "" || p != nil || evidence.Interactive != nil || evidence.MixedExit != nil || evidence.FailedCommands != 0 || !evidence.DiscardedPlan.valid(old) || evidence.DiscardedPlan.CompletedAt > s.Now() {
			return "", empty, recoveryBase{}, ErrConflict
		}
		return native, evidence, base, nil
	}
	if m := evidence.MixedExit; m != nil {
		if p != nil || evidence.Interactive != nil || old.Attempt < 2 || old.Generation != old.Attempt || old.InputBoundaryParent == "" || old.ParentRunID == "" ||
			m.NativeCalls > 32768 || m.NonzeroExits < 1 || m.NonzeroExits >= m.NativeCommands || int64(m.NativeCommands-m.MissingCommands) > old.Cursor || m.CompletedAt > s.Now() {
			return "", empty, recoveryBase{}, ErrConflict
		}
		p = &m.ProjectionRecovery
	}
	if a := evidence.Interactive; a != nil {
		if p != nil || old.Generation != 1 || old.Attempt != 1 || a.FailedHooks != 1 || a.NativeCalls > 32768 || a.TerminalWrites < 1 ||
			a.TerminalWrites > a.NativeCalls-a.NativeCommands || a.NonzeroExits < 0 || a.NonzeroExits >= a.NativeCommands || int64(a.NativeCommands-a.MissingCommands) > old.Cursor || a.CompletedAt > s.Now() {
			return "", empty, recoveryBase{}, ErrConflict
		}
		p = &a.ProjectionRecovery
	}
	if d := evidence.DoCompletion; d != nil {
		if p != nil || evidence.Interactive != nil || evidence.MixedExit != nil || d.NativeCalls > 32768 || d.NonzeroExits < 0 ||
			d.NonzeroExits >= d.NativeCommands || int64(d.NativeCommands-d.MissingCommands) > old.Cursor || d.CompletedAt > s.Now() {
			return "", empty, recoveryBase{}, ErrConflict
		}
		p = &d.ProjectionRecovery
	}
	// The historical failure-only ledger has no proof about stdin or
	// intermediate process polls. Never use it to unlock a first checkout.
	if native == "" || evidence.DiscardedPlan != nil || p == nil && (old.InputBoundaryParent == "" || evidence.FailedCommands < 1) || p != nil && (evidence.FailedCommands != 0 ||
		p.NativeCalls < p.NativeCommands || p.NativeCommands <= p.MissingCommands || p.MissingCommands <= 0 ||
		p.CompletedAt <= proof.At || len(p.Digest) != 64 || !recoveryTree.MatchString(p.Digest)) {
		return "", empty, recoveryBase{}, ErrConflict
	}
	return native, evidence, base, nil
}

// Inspection neither mints a capability nor records a decision. Replan must
// independently repeat the same checks and match this tree before freezing it.
func (s *Service) InspectStageFailure(ctx context.Context, id, runID string, in StageControlInput) (StageRecoveryPreview, error) {
	var result StageRecoveryPreview
	if in.Worktree != nil || in.Recovery == nil || in.Recovery.EffectsReviewed || in.Recovery.ExpectedTreeSHA != "" || in.Recovery.ExpectedProjectionDigest != "" || in.Instruction != "" || in.Workflow != nil || in.TargetStepIndex != nil || in.ExpectedSnapshotSHA != "" || strings.TrimSpace(in.RequestID) == "" || len(in.RequestID) > 160 {
		return result, ErrInvalid
	}
	unlock := s.lockExecution(id)
	defer unlock()
	item, err := s.store.GetRequirement(ctx, id)
	if err != nil {
		return result, recoveryReadError(err)
	}
	r := item.activeRun()
	if r == nil || r.ID != runID || r.Revision != in.ExpectedRevision || r.Revision != item.ExecutionRevision {
		return result, ErrConflict
	}
	_, evidence, base, err := s.verifyRecovery(ctx, item, *r, in.Recovery.ExpectedEventID)
	if err != nil {
		return result, err
	}
	freezer, ok := s.submitter.(recoveryFreezer)
	if !ok {
		return result, ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	tree, changes, err := freezer.InspectRecoveryTree(bounded, item, r.InputBoundarySHA)
	if err != nil {
		return result, recoveryReadError(err)
	}
	if !recoveryTree.MatchString(tree) || changes < 0 {
		return result, ErrConflict
	}
	if r.Stage == "plan" {
		if _, err := s.planRecoveryInput(bounded, item, *r, base.gitParent, tree, changes); err != nil {
			return result, err
		}
	}
	return StageRecoveryPreview{EventID: r.Unconfirmed.EventID, TreeSHA: tree, StageRecoveryEvidence: evidence, ChangedFiles: changes}, nil
}

// Only a fresh plan may inherit a reconciled failure. Do not replay the
// command, move the activity cursor, treat it as a stop or create a candidate.
// ControlStage holds this requirement's execution lock across the inspection.
func (s *Service) replanHeldStage(ctx context.Context, item Requirement, old StageRun, in StageControlInput, instruction string, record func(*StageRun, string)) (Requirement, StageRun, error) {
	input := in.Recovery
	if input == nil || !input.EffectsReviewed || !recoveryTree.MatchString(input.ExpectedTreeSHA) ||
		strings.TrimSpace(in.RequestID) == "" || in.Workflow != nil || in.ExpectedSnapshotSHA != "" || in.autoLoopID != "" || in.TargetStepIndex == nil || *in.TargetStepIndex != 0 {
		return item, old, fmt.Errorf("%w: 请核对外部影响、提交现场树 SHA 并从首步重新规划，不可更改配置", ErrInvalid)
	}
	// saveReplan persists the trimmed instruction. Do not accept a new
	// request whose digest cannot be reconstructed from its receipt.
	if in.Instruction != instruction {
		return item, old, fmt.Errorf("%w: 请去除纠偏指导首尾空白", ErrInvalid)
	}
	native, evidence, base, err := s.verifyRecovery(ctx, item, old, input.ExpectedEventID)
	if err != nil {
		return item, old, err
	}
	digest := ""
	if p := evidence.Projection; p != nil {
		digest = p.Digest
	} else if evidence.DoCompletion != nil {
		digest = evidence.DoCompletion.Digest
	} else if evidence.MixedExit != nil {
		digest = evidence.MixedExit.Digest
	} else if evidence.Interactive != nil {
		digest = evidence.Interactive.Digest
	} else if evidence.DiscardedPlan != nil {
		digest = evidence.DiscardedPlan.Digest
	}
	if digest != input.ExpectedProjectionDigest {
		return item, old, fmt.Errorf("%w: 原生回执与核对时不符，请重新核对", ErrConflict)
	}
	freezer, ok := s.submitter.(recoveryFreezer)
	if !ok {
		return item, old, ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = s.checkLinkedBoundary(bounded, item, base.gitParent); err != nil {
		return item, old, recoveryReadError(err)
	}
	var boundary ReviewSnapshot
	if old.Stage == "plan" {
		tree, changes, e := freezer.InspectRecoveryTree(bounded, item, old.InputBoundarySHA)
		if e != nil {
			return item, old, recoveryReadError(e)
		}
		boundary, err = s.planRecoveryInput(bounded, item, old, base.gitParent, tree, changes)
	} else {
		if evidence.LostRun != nil {
			tree, _, e := freezer.InspectRecoveryTree(bounded, item, old.InputBoundarySHA)
			if e != nil {
				return item, old, recoveryReadError(e)
			}
			if tree != input.ExpectedTreeSHA {
				return item, old, ErrConflict
			}
		}
		boundary, err = freezer.FreezeRecoveryBoundary(bounded, item, base.gitParent, input.ExpectedTreeSHA)
	}
	if err != nil {
		return item, old, recoveryReadError(err)
	}
	if boundary.CommitSHA == "" || boundary.TreeSHA != input.ExpectedTreeSHA || boundary.BaseSHA != base.gitParent {
		return item, old, ErrConflict
	}
	if err = s.checkLinkedBoundary(bounded, item, base.gitParent); err != nil {
		return item, old, recoveryReadError(err)
	}
	if err = s.verifyStageBoundary(ctx, item, boundary.CommitSHA, old.InputBoundaryParent); err != nil {
		return item, old, recoveryReadError(err)
	}
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	fresh, err := s.store.GetRequirement(ctx, item.ID)
	if err != nil {
		return item, old, recoveryReadError(err)
	}
	r := fresh.activeRun()
	if !sameDispatchSnapshot(item, fresh) || r == nil || !reflect.DeepEqual(old, *r) {
		return fresh, old, fmt.Errorf("%w: 核对期间阶段已变化", ErrConflict)
	}
	if old.Stage == "plan" && !eligiblePlanDiscardHold(fresh, *r) {
		return fresh, old, ErrConflict
	}
	if err = s.checkRecoveryWorkspace(ctx, fresh, *r); err != nil {
		return fresh, old, err
	}
	if base.sources != nil {
		if err = base.sources.verify(ctx, s, fresh); err != nil {
			return fresh, old, recoveryReadError(err)
		}
	}
	record(r, r.ID)
	r.Status = "failed"
	r.CurrentAction, r.NextAction = "原轮次失败，已核对迟到的失败回执和外部影响", ""
	if evidence.Projection != nil || evidence.Interactive != nil || evidence.MixedExit != nil {
		r.CurrentAction = "管理端时间线写入失败，已核对原生完成回执和外部影响，未验收"
	}
	if evidence.LostRun != nil {
		r.CurrentAction = "原生轮次因服务重启失联，已核对工作区无变更与外部影响，未验收"
	}
	r.Recovery = &StageRecovery{NativeTurnID: native, StageRecoveryEvidence: evidence, TreeSHA: boundary.TreeSHA, EffectsReviewed: true, At: s.Now()}
	if r.Stage == "plan" {
		if evidence.LostRun != nil {
			r.CurrentAction = "只读规划因服务重启失联，已核对工作区无变更与外部影响；未采用该计划，未验收"
		} else {
			r.CurrentAction = "只读规划时间线写入失败，已核对现场；未采用该计划，未验收"
		}
	} else {
		r.BoundarySHA, r.BoundaryParent, r.BoundaryTurnID = boundary.CommitSHA, old.InputBoundaryParent, r.TurnID
	}
	if err = s.saveReplan(ctx, &fresh, r, in, instruction, 0); err != nil {
		return fresh, *r, ErrStageRecoverySave
	}
	return fresh, *r, nil
}

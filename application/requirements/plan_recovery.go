package requirements

import (
	"context"
	"fmt"
)

// Keep this separate from Do's all-success projection: older readers must
// never report a missing process item as a successful command execution.
type DiscardedPlan struct {
	ProjectionRecovery
	DraftSHA256    string `json:"draftSha256,omitempty"`
	NonzeroExits   int    `json:"nonzeroExits"`
	SandboxDenials int    `json:"sandboxDenials"`
	WebSearches    int    `json:"webSearches"`
	Discoveries    int    `json:"discoveries"`
}

func (p *DiscardedPlan) valid(r StageRun) bool {
	if p == nil || r.Unconfirmed == nil {
		return false
	}
	if p.MissingCommands == 0 {
		// A failed draft, not an adopted Plan or a late command suffix.
		return len(p.DraftSHA256) == 64 && recoveryTree.MatchString(p.DraftSHA256) &&
			p.NativeCommands > 0 && p.NativeCommands == p.NativeCalls && p.NativeCalls <= 32768 && int64(p.NativeCommands) <= r.Cursor &&
			p.NonzeroExits == 0 && p.SandboxDenials == 0 && p.WebSearches == 0 && p.Discoveries >= 0 && p.Discoveries <= 32768 &&
			r.CreatedAt > 0 && p.CompletedAt >= r.CreatedAt && p.CompletedAt != r.Unconfirmed.At && len(p.Digest) == 64 && recoveryTree.MatchString(p.Digest)
	}
	return p.DraftSHA256 == "" && p.NativeCalls <= 32768 && p.NativeCalls >= p.NativeCommands+p.SandboxDenials &&
		p.NativeCommands <= p.NativeCalls && p.NativeCommands > p.MissingCommands && p.MissingCommands > 0 && int64(p.NativeCommands-p.MissingCommands) <= r.Cursor &&
		p.NonzeroExits >= 0 && p.NonzeroExits <= p.NativeCommands && p.SandboxDenials >= 0 && p.SandboxDenials <= 1 &&
		p.WebSearches >= 0 && p.WebSearches <= 32768 && p.Discoveries >= 0 && p.Discoveries <= 32768 &&
		p.CompletedAt > r.Unconfirmed.At && len(p.Digest) == 64 && recoveryTree.MatchString(p.Digest)
}

// Only an explicitly capable local runtime may advertise Plan recovery.
// Older services already advertise projection recovery for Do.
func (s *Service) SupportsPlanRecovery() bool {
	verifier, ok := s.stageRuntime.(interface{ SupportsPlanRecovery() bool })
	_, snapshots := s.submitter.(stageSnapshotReader)
	return ok && snapshots && s.SupportsStageProjectionRecovery() && verifier.SupportsPlanRecovery()
}

// Plan does not own the card's Do session, a checkpoint exit or any step
// outputs. Only a fresh first Plan can be discarded. Never resume its thread.
func eligiblePlanHold(item Requirement, r StageRun) bool {
	if r.Stage != "plan" || r.Generation != 1 || r.Attempt != 1 || r.Unconfirmed == nil || r.Cursor < 1 || r.Cursor >= r.Unconfirmed.Seq ||
		r.LastActivityAt != r.Unconfirmed.At || r.BoundaryTurnID != "" || r.BoundaryParent != "" || r.OutputSummary != "" || r.Verdict != "" ||
		r.DeferredLoopID != "" || len(r.ControlReceipts) != 0 || item.SessionID != "" || item.TurnID != "" || item.Progress != 0 ||
		(item.CurrentStepIndex != 0 && !(item.CurrentStepIndex == -1 && r.Revision == 1 && len(item.StageRuns) == 1)) ||
		len(item.Steps) == 0 || !recoveryTree.MatchString(r.InputBoundarySHA) || (!recoveryTree.MatchString(r.InputBoundaryParent) && !publishedRecoveryInput(item, r)) || r.verifyDispatchIdentity() != nil {
		return false
	}
	origin, err := item.StageSessionOrigin(r)
	if err != nil || origin != r.ID || r.SessionID != StageSessionID(origin) {
		return false
	}
	for _, step := range item.Steps {
		if step.Status != "pending" || step.StartedAt != 0 || step.CompletedAt != 0 || step.OutputSummary != "" {
			return false
		}
	}
	prior := item.StageRuns[:len(item.StageRuns)-1]
	for i := range prior {
		if prior[i].Revision >= r.Revision || prior[i].ID == r.ID || r.sharesExecution(&prior[i]) {
			return false
		}
	}
	if len(prior) == 0 {
		return r.ParentRunID == "" && r.Revision == 1
	}
	last := prior[len(prior)-1]
	sha, parent, err := last.continuationBoundary()
	return err == nil && r.ParentRunID == last.ID && r.Revision == last.Revision+1 && r.InputBoundarySHA == sha && r.InputBoundaryParent == parent
}

func eligiblePlanDiscardHold(item Requirement, r StageRun) bool {
	if r.Stage != "plan" {
		return planDiscardFail("stage")
	}
	if r.Generation < 1 || r.Attempt < 1 {
		return planDiscardFail("gen_attempt")
	}
	if r.Unconfirmed == nil || r.Cursor < 1 || r.Cursor >= r.Unconfirmed.Seq {
		return planDiscardFail("cursor_unconf")
	}
	if r.LastActivityAt != r.Unconfirmed.At {
		return planDiscardFail("last_act")
	}
	if r.BoundaryTurnID != "" || r.BoundaryParent != "" || r.OutputSummary != "" || r.Verdict != "" {
		return planDiscardFail("boundary_out")
	}
	if r.DeferredLoopID != "" {
		return planDiscardFail("loop")
	}
	if item.SessionID != "" || item.TurnID != "" || item.Progress != 0 {
		return planDiscardFail("item_sess")
	}
	if item.CurrentStepIndex != 0 {
		return planDiscardFail("item_stepidx")
	}
	if len(item.Steps) == 0 {
		return planDiscardFail("steps_empty")
	}
	if !recoveryTree.MatchString(r.InputBoundarySHA) {
		return planDiscardFail("bsha_fmt")
	}
	if !recoveryTree.MatchString(r.InputBoundaryParent) && !publishedRecoveryInput(item, r) {
		return planDiscardFail("bparent_fmt")
	}
	if r.verifyDispatchIdentity() != nil {
		return planDiscardFail("identity")
	}
	origin, err := item.StageSessionOrigin(r)
	if err != nil {
		return planDiscardFail("origin_err:" + err.Error())
	}
	if r.SessionID != StageSessionID(origin) {
		return planDiscardFail("sess_mismatch")
	}
	for _, step := range item.Steps {
		if step.Status != "pending" || step.StartedAt != 0 || step.CompletedAt != 0 || step.OutputSummary != "" {
			return planDiscardFail("step_nonpending")
		}
	}
	if len(item.StageRuns) == 0 || item.StageRuns[len(item.StageRuns)-1].ID != r.ID {
		return planDiscardFail("not_last_run")
	}
	originIdx := -1
	for i := range item.StageRuns[:len(item.StageRuns)-1] {
		prior := item.StageRuns[i]
		if prior.ID == r.ID || prior.Revision > r.Revision {
			return planDiscardFail("prior_rev")
		}
		if prior.ID == origin {
			originIdx = i
		}
	}
	if originIdx < 0 {
		return planDiscardFail("origin_not_in_prior")
	}
	if originIdx == 0 {
		if r.Revision != 1 {
			return planDiscardFail("origin0_rev")
		}
		return true
	}
	prev := &item.StageRuns[originIdx-1]
	if prev.Revision >= r.Revision {
		return planDiscardFail("prev_rev_ge")
	}
	sha, parent, berr := prev.continuationBoundary()
	if berr != nil || r.InputBoundarySHA != sha || r.InputBoundaryParent != parent {
		return planDiscardFail("input_boundary_link")
	}
	return true
}

func planDiscardFail(reason string) bool {
	fmt.Printf("plan_discard_hold_reject reason=%s\n", reason)
	return false
}

// Verify the original commit's raw tree and parent as well as the current
// workspace. Unlike a Do recovery, never write a ref or adopt new contents.
func (s *Service) planRecoveryInput(ctx context.Context, item Requirement, r StageRun, gitParent, tree string, changes int) (ReviewSnapshot, error) {
	reader, ok := s.submitter.(stageSnapshotReader)
	if !ok {
		return ReviewSnapshot{}, ErrUnavailable
	}
	if changes != 0 || !recoveryTree.MatchString(tree) {
		return ReviewSnapshot{}, fmt.Errorf("%w: 只读规划期间工作区已变化，不能交接", ErrConflict)
	}
	input, err := reader.DescribeReviewSnapshot(ctx, item, r.InputBoundarySHA, gitParent)
	if err != nil {
		return ReviewSnapshot{}, recoveryReadError(err)
	}
	if input.CommitSHA != r.InputBoundarySHA || input.BaseSHA != gitParent || input.TreeSHA != tree {
		return ReviewSnapshot{}, ErrConflict
	}
	return input, nil
}

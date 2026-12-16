package requirements

import (
	"context"
	"fmt"
	"time"
)

// Record a boundary while the source turn is quiescent; future rework compares
// against these exact objects, never against whatever happens to be on disk then.
func (s *Service) stageBoundary(ctx context.Context, item Requirement) (string, string, error) {
	all, e := s.store.ListRequirements(ctx)
	if e != nil {
		return "", "", e
	}
	parent := ""
	if p := latestReviewedWorkspaceVersion(all, item.WorkspacePath); p != nil {
		parent = p.CommitSHA
	}
	checkpoint, err := s.freezeStageBoundary(ctx, item, parent)
	return checkpoint.CommitSHA, parent, err
}

func (s *Service) freezeStageBoundary(ctx context.Context, item Requirement, parent string) (ReviewSnapshot, error) {
	freezer, ok := s.submitter.(ReviewSnapshotter)
	if !ok {
		return ReviewSnapshot{}, ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := s.checkLinkedBoundary(bounded, item, parent); err != nil {
		return ReviewSnapshot{}, err
	}
	checkpoint, err := freezer.PrepareReviewSnapshot(bounded, item, "阶段工作区交接 "+item.ID, parent)
	if err != nil {
		return ReviewSnapshot{}, err
	}
	if checkpoint.CommitSHA == "" || checkpoint.TreeSHA == "" {
		return ReviewSnapshot{}, fmt.Errorf("%w: 缺少持久工作区交接快照", ErrConflict)
	}
	if err := s.checkLinkedBoundary(bounded, item, parent); err != nil {
		return ReviewSnapshot{}, err
	}
	return checkpoint, nil
}

// A completed read-only Plan may become stale while another card delivers a
// new workspace version. Before any implementation has started, plan again
// from exactly the independently reviewed tree. Never adopt live drift.
func (s *Service) planBoundaryAfterSibling(ctx context.Context, item Requirement, plan StageRun, sibling Requirement) (string, error) {
	if !canRebasePlan(&item, &plan, &sibling) {
		return "", fmt.Errorf("%w: 工作区验收基线已变化，不能使用原规划启动执行", ErrConflict)
	}
	if err := s.checkStageAccount(ctx, item.Workflow.Plan); err != nil {
		return "", err
	}
	// Use the same durable revision, snapshot and execution evidence required
	// for source delivery, without creating a publication.
	accepted, err := s.publicationPlan(ctx, sibling)
	if err != nil {
		return "", err
	}
	if err := s.stageRuntime.VerifyStageStopped(ctx, item, plan); err != nil {
		return "", err
	}
	if err := s.verifyStageWorkspace(ctx, item, accepted.CandidateSHA); err != nil {
		return "", err
	}
	checkpoint, err := s.freezeStageBoundary(ctx, item, accepted.CandidateSHA)
	if err != nil {
		return "", err
	}
	if checkpoint.BaseSHA != accepted.CandidateSHA || checkpoint.TreeSHA != accepted.SourceTree {
		return "", fmt.Errorf("%w: 重新规划时工作区发生变化，未采用该快照", ErrConflict)
	}
	return checkpoint.CommitSHA, nil
}

// Structural eligibility only. Dispatch must also verify the receipt, stopped
// session and actual disk tree before rebasing the read-only Plan.
func canRebasePlan(item *Requirement, plan *StageRun, sibling *Requirement) bool {
	local := func(kind string) bool { return kind == "" || kind == WorkspaceKindLocal }
	return local(item.WorkspaceKind) && local(sibling.WorkspaceKind) && sibling.WorkspacePath == item.WorkspacePath &&
		sibling.ID != item.ID && sibling.SubmittedAt > plan.CreatedAt && sibling.Workflow != nil && untouchedPlan(item, plan)
}

func untouchedPlan(item *Requirement, plan *StageRun) bool {
	if item.Status != StatusReady || item.ActiveStageRunID != plan.ID || plan.Revision != item.ExecutionRevision ||
		plan.Stage != "plan" || plan.Status != "completed" || plan.ControlIntent != "" ||
		plan.CreatedAt <= 0 || plan.SessionID == "" || plan.TurnID == "" || plan.NativeThreadID == "" || plan.OutputSummary == "" ||
		item.WorkspacePath == "" ||
		item.SessionID != "" || item.TurnID != "" || item.ReviewSnapshot != nil || len(item.Steps) == 0 {
		return false
	}
	for _, run := range item.StageRuns {
		if run.Revision == item.ExecutionRevision && run.Stage != "plan" {
			return false
		}
	}
	for _, step := range item.Steps {
		if step.Status != "pending" || step.StartedAt != 0 || step.CompletedAt != 0 || step.OutputSummary != "" {
			return false
		}
	}
	return true
}

func (s *Service) verifyStageBoundary(ctx context.Context, item Requirement, sha, parent string) error {
	all, e := s.store.ListRequirements(ctx)
	if e != nil {
		return e
	}
	latest := ""
	if p := latestReviewedWorkspaceVersion(all, item.WorkspacePath); p != nil {
		latest = p.CommitSHA
	}
	if latest != parent {
		return fmt.Errorf("%w: 工作区验收基线已变化，请核对后交接", ErrConflict)
	}
	return s.verifyStageWorkspace(ctx, item, sha)
}

func (s *Service) verifyStageWorkspace(ctx context.Context, item Requirement, sha string) error {
	verifier, ok := s.submitter.(WorkspaceVerifier)
	if !ok {
		return ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return verifier.VerifyWorkspace(bounded, item, sha)
}

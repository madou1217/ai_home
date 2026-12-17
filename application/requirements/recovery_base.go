package requirements

import (
	"context"
	"fmt"
	"time"
)

// The first dispatch in a fresh worktree has no reviewed workspace parent.
// Its immutable Git input must still be the exact published dependency, not
// the current HEAD, a dirty checkout captured on dispatch or an arbitrary tip.
func firstPublishedInput(item Requirement, r StageRun) bool {
	if !item.RequirePublishedDeps || len(item.DependsOn) == 0 || item.ExecutionRevision != 1 ||
		r.Revision != 1 || r.Attempt != 1 || r.Generation != 1 || r.InputBoundaryParent != "" ||
		r.ID == "" || r.ID != item.ActiveStageRunID || !recoveryTree.MatchString(r.InputBoundarySHA) ||
		r.BoundaryParent != "" || r.BoundaryTurnID != "" || r.verifyDispatchIdentity() != nil {
		return false
	}
	if r.Stage == "plan" {
		return len(item.StageRuns) == 1 && r.ParentRunID == ""
	}
	if r.Stage != "do" || len(item.StageRuns) != 2 || item.StageRuns[1].ID != r.ID {
		return false
	}
	plan := item.StageRuns[0]
	return plan.ID == r.ParentRunID && plan.ParentRunID == "" && plan.Stage == "plan" && plan.Status == "completed" &&
		plan.Attempt == 1 && plan.Generation == 1 && plan.Revision == r.Revision && plan.ControlIntent == "" && plan.Recovery == nil &&
		plan.InputBoundarySHA == r.InputBoundarySHA && plan.InputBoundaryParent == "" && plan.BoundarySHA == "" &&
		plan.verifyIdentity() == nil && !r.sharesExecution(&plan)
}

// Keep the Git parent separate from InputBoundaryParent. The latter stays
// empty on handoff so a new local acceptance still invalidates this claim.
type recoveryBase struct {
	gitParent string
	sources   dependencySources
}

func (s *Service) recoveryBase(ctx context.Context, item Requirement, r StageRun) (recoveryBase, error) {
	if r.InputBoundaryParent != "" {
		if move := item.StageWorktree(); move != nil {
			sources, err := s.inspectDependencySources(ctx, item)
			if err != nil {
				return recoveryBase{}, recoveryReadError(err)
			}
			if move.ExpectedBaseSHA != r.InputBoundaryParent || sources[move.BaseRequirementID].SourceCommit != r.InputBoundaryParent {
				return recoveryBase{}, ErrConflict
			}
			return recoveryBase{gitParent: r.InputBoundaryParent, sources: sources}, nil
		}
		return recoveryBase{gitParent: r.InputBoundaryParent}, nil
	}
	reader, ok := s.submitter.(stageSnapshotReader)
	if !ok {
		return recoveryBase{}, ErrConflict
	}
	if !publishedRecoveryInput(item, r) {
		// A legacy workspace without a reviewed baseline can still recover when
		// its immutable input checkpoint is directly based on a published
		// dependency commit; the base comes from that checkpoint commit itself.
		bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		input, err := reader.DescribeReviewSnapshot(bounded, item, r.InputBoundarySHA, "")
		if err != nil {
			return recoveryBase{}, recoveryReadError(err)
		}
		if input.CommitSHA != r.InputBoundarySHA || input.Mode != "local" || !recoveryTree.MatchString(input.BaseSHA) || !recoveryTree.MatchString(input.TreeSHA) {
			return recoveryBase{}, ErrConflict
		}
		sources, err := s.inspectDependencySources(bounded, item)
		if err != nil {
			return recoveryBase{}, recoveryReadError(err)
		}
		for _, source := range sources {
			if source.SourceCommit == input.BaseSHA {
				return recoveryBase{gitParent: input.BaseSHA, sources: sources}, nil
			}
		}
		return recoveryBase{}, fmt.Errorf("%w: 恢复输入与已发布前置源码不符", ErrConflict)
	}
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	initial := item.StageRuns[0]
	if r.Revision > 1 {
		refs, ok := s.submitter.(reworkCheckpointReader)
		do := item.StageRuns[len(item.StageRuns)-3]
		if !ok || refs.VerifyReworkCheckpoint(bounded, item, item.ID, initial.InputBoundarySHA) != nil || refs.VerifyReworkCheckpoint(bounded, item, do.SessionID, r.InputBoundarySHA) != nil {
			return recoveryBase{}, fmt.Errorf("%w: 缺少原始输入或退回版本的直接检查点", ErrConflict)
		}
	}
	input, err := reader.DescribeReviewSnapshot(bounded, item, initial.InputBoundarySHA, "")
	if err != nil {
		return recoveryBase{}, recoveryReadError(err)
	}
	if input.CommitSHA != initial.InputBoundarySHA || input.Mode != "local" || !recoveryTree.MatchString(input.BaseSHA) ||
		!recoveryTree.MatchString(input.TreeSHA) || input.TotalFiles != 0 {
		return recoveryBase{}, fmt.Errorf("%w: 首次交接输入不是未改动的源码基线", ErrConflict)
	}
	sources, err := s.inspectDependencySources(bounded, item)
	if err != nil {
		return recoveryBase{}, recoveryReadError(err)
	}
	if r.Revision > 1 {
		for _, src := range sources {
			if src.PublishedAt > initial.CreatedAt {
				return recoveryBase{}, ErrConflict
			}
		}
	}
	for _, source := range sources {
		if source.SourceCommit == input.BaseSHA && source.SourceTree == input.TreeSHA {
			return recoveryBase{gitParent: input.BaseSHA, sources: sources}, nil
		}
	}
	return recoveryBase{}, fmt.Errorf("%w: 首次交接输入与已发布前置源码不符", ErrConflict)
}

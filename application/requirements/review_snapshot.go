package requirements

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ReviewSnapshotter separates freezing an inspectable candidate from approving it.
type ReviewSnapshotter interface {
	PrepareReviewSnapshot(ctx context.Context, item Requirement, message string, comparisonBases ...string) (ReviewSnapshot, error)
}

type WorkspaceVerifier interface {
	VerifyWorkspace(ctx context.Context, item Requirement, commit string) error
}

// PrepareReviewSnapshot captures a candidate before a reviewer supplies a verdict.
// It never approves a candidate or advances the requirement to done.
func (service *Service) PrepareReviewSnapshot(ctx context.Context, id string, expectedRevision int, message string) (Requirement, error) {
	return service.PrepareReviewSnapshotAt(ctx, id, expectedRevision, message, nil)
}

// PrepareReviewSnapshotAt guards a manual preparation even if another viewer
// prepared a different snapshot within the same execution revision.
func (service *Service) PrepareReviewSnapshotAt(ctx context.Context, id string, expectedRevision int, message string, expectedUpdatedAt *int64) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	message = strings.TrimSpace(message)
	if len([]rune(message)) > 1000 {
		return Requirement{}, fmt.Errorf("%w: 快照说明最多 1000 字", ErrInvalid)
	}
	service.submitMu.Lock()
	item, err := service.store.GetRequirement(ctx, id)
	if err == nil && expectedUpdatedAt != nil && *expectedUpdatedAt != item.UpdatedAt {
		err = ErrEditConflict
	}
	if err == nil {
		err = service.requireReviewable(ctx, item, expectedRevision)
	}
	if err == nil && item.Workflow != nil && item.ReviewSnapshot != nil {
		// A repeat request must not clear an existing verdict or approval.
		service.submitMu.Unlock()
		if message != "" && message != item.ReviewSnapshot.Message {
			return Requirement{}, fmt.Errorf("%w: 阶段候选已固定，请通过纠偏重新规划", ErrConflict)
		}
		if err := item.checkReviewSource(); err != nil {
			return Requirement{}, err
		}
		syncStageProjection(&item, item.activeRun())
		return item, nil
	}
	if err == nil && (item.ReviewedAt != 0 || item.ReviewedCommitSHA != "" || item.ReviewSummary != "" || item.ReviewedRevision != 0) {
		err = fmt.Errorf("%w: 已记录验收，不能替换原审核候选", ErrConflict)
	}
	if err == nil && item.ReviewSnapshot != nil && expectedUpdatedAt == nil {
		err = ErrEditConflict
	}
	baseline := workspaceStartCheck{path: item.WorkspacePath, checkBaseline: item.Workflow != nil}
	if err == nil {
		all, listErr := service.store.ListRequirements(ctx)
		if listErr != nil {
			err = listErr
		} else if latest := latestReviewedWorkspaceVersion(all, item.WorkspacePath); latest != nil {
			baseline.baselineID, baseline.baselineSHA = latest.ID, latest.CommitSHA
		}
	}
	preparer, available := service.submitter.(ReviewSnapshotter)
	service.submitMu.Unlock()
	if err != nil {
		return Requirement{}, err
	}
	if !available && item.Workflow == nil {
		return Requirement{}, fmt.Errorf("%w: 固定待审快照的能力未就绪", ErrUnavailable)
	}
	if message == "" {
		message = item.Title
	}
	snapshotCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	var candidate ReviewSnapshot
	if item.Workflow != nil {
		candidate, err = service.readDoSnapshot(snapshotCtx, item, baseline.baselineSHA)
	} else {
		candidate, err = preparer.PrepareReviewSnapshot(snapshotCtx, item, message, baseline.baselineSHA)
	}
	cancel()
	if err != nil {
		return Requirement{}, err
	}
	if strings.TrimSpace(candidate.CommitSHA) == "" || strings.TrimSpace(candidate.TreeSHA) == "" {
		return Requirement{}, fmt.Errorf("%w: 未返回有效待审快照", ErrUnavailable)
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetRequirement(persistCtx, id)
	if err != nil {
		return Requirement{}, err
	}
	if !sameDispatchSnapshot(current, item) || current.Workflow != nil && (current.ReviewSnapshot != nil || current.ReviewedAt != 0 || current.ReviewedCommitSHA != "") {
		return Requirement{}, fmt.Errorf("%w: 准备快照时需求已变化，请重新检查", ErrConflict)
	}
	candidate.Revision, candidate.CreatedAt, candidate.Message = current.ExecutionRevision, max(service.Now(), current.UpdatedAt+1), message
	current.ReviewSnapshot = &candidate
	if current.Workflow != nil {
		if err := current.checkReviewSource(); err != nil {
			return Requirement{}, err
		}
		if err := service.checkWorkspaceBaselineStillCurrent(persistCtx, baseline); err != nil {
			return Requirement{}, err
		}
	}
	current.ReviewSummary, current.ReviewedAt, current.ReviewedRevision = "", 0, 0
	current.ReviewedCommitSHA, current.ReviewedCommitMode = "", ""
	current.CommitMessage, current.CommitError = message, ""
	current.UpdatedAt = candidate.CreatedAt
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: "review.snapshot",
		Message: fmt.Sprintf("待审快照已固定：%s\n相对基线共 %d 个文件，请检查这一版本后给出 Review 结论", candidate.CommitSHA, candidate.TotalFiles),
		At:      current.UpdatedAt, StepIndex: -1, Revision: current.ExecutionRevision, Actor: "reviewer", Progress: current.Progress}
	if err := service.store.SaveRequirementEdit(persistCtx, current, item.UpdatedAt, event); err != nil {
		return Requirement{}, err
	}
	service.Notify()
	return current, nil
}

func (service *Service) requireReviewable(ctx context.Context, item Requirement, expectedRevision int) error {
	if expectedRevision < 1 || expectedRevision != item.ExecutionRevision {
		return fmt.Errorf("%w: 需求修订已变化，请重新检查当前产物后 Review", ErrConflict)
	}
	if item.Status != StatusReview {
		return fmt.Errorf("%w: 只有 Review 阶段可准备快照和记录审核结论", ErrConflict)
	}
	if err := executionEvidence(item); err != nil {
		return err
	}
	if err := service.verifyStageEvidence(ctx, &item, true); err != nil {
		return err
	}
	if err := service.loopReviewEvidence(ctx, item); err != nil {
		return err
	}
	for _, guidance := range item.Interventions {
		if guidance.Status == "pending" {
			return fmt.Errorf("%w: 纠偏尚未送达执行器", ErrConflict)
		}
	}
	return nil
}

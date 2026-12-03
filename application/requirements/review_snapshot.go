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
	unlock := service.lockExecution(id)
	defer unlock()
	message = strings.TrimSpace(message)
	if len([]rune(message)) > 1000 {
		return Requirement{}, fmt.Errorf("%w: 快照说明最多 1000 字", ErrInvalid)
	}
	service.submitMu.Lock()
	item, err := service.store.GetRequirement(ctx, id)
	if err == nil {
		err = service.requireReviewable(ctx, item, expectedRevision)
	}
	comparisonBase := ""
	if err == nil {
		all, listErr := service.store.ListRequirements(ctx)
		if listErr != nil {
			err = listErr
		} else if latest := latestReviewedWorkspaceVersion(all, item.WorkspacePath); latest != nil {
			comparisonBase = latest.CommitSHA
		}
	}
	preparer, available := service.submitter.(ReviewSnapshotter)
	service.submitMu.Unlock()
	if err != nil {
		return Requirement{}, err
	}
	if !available {
		return Requirement{}, fmt.Errorf("%w: 固定待审快照的能力未就绪", ErrUnavailable)
	}
	if message == "" {
		message = item.Title
	}
	snapshotCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	candidate, err := preparer.PrepareReviewSnapshot(snapshotCtx, item, message, comparisonBase)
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
	if current.Status != StatusReview || current.ExecutionRevision != item.ExecutionRevision ||
		current.SessionID != item.SessionID || current.TurnID != item.TurnID ||
		current.WorkspacePath != item.WorkspacePath || current.WorkspaceKind != item.WorkspaceKind {
		return Requirement{}, fmt.Errorf("%w: 准备快照时需求已变化，请重新检查", ErrConflict)
	}
	candidate.Revision, candidate.CreatedAt, candidate.Message = current.ExecutionRevision, service.Now(), message
	current.ReviewSnapshot = &candidate
	current.ReviewSummary, current.ReviewedAt, current.ReviewedRevision = "", 0, 0
	current.ReviewedCommitSHA, current.ReviewedCommitMode = "", ""
	current.CommitMessage, current.CommitError = message, ""
	current.UpdatedAt = service.Now()
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: "review.snapshot",
		Message: fmt.Sprintf("待审快照已固定：%s\n相对基线共 %d 个文件，请检查这一版本后给出 Review 结论", candidate.CommitSHA, candidate.TotalFiles),
		At:      current.UpdatedAt, StepIndex: -1, Revision: current.ExecutionRevision, Actor: "reviewer", Progress: current.Progress}
	if err := service.store.SaveRequirementWithEvent(persistCtx, current, event); err != nil {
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

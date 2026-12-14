package requirements

import (
	"context"
	"fmt"
	"strings"
)

// RecordReview approves only the candidate already shown to the reviewer.
// It performs no live-workspace snapshotting.
func (service *Service) RecordReview(ctx context.Context, id, summary string, expectedRevision int, message string, expectedSnapshotSHAs ...string) (Requirement, error) {
	summary = strings.TrimSpace(summary)
	if len([]rune(summary)) < 20 || len([]rune(summary)) > 20000 {
		return Requirement{}, fmt.Errorf("%w: Review 结论需 20–20000 字，说明改动检查、实际验证结果和遗留风险", ErrInvalid)
	}
	expectedSHA := ""
	if len(expectedSnapshotSHAs) == 1 {
		expectedSHA = strings.TrimSpace(expectedSnapshotSHAs[0])
	}
	if expectedSHA == "" {
		return Requirement{}, fmt.Errorf("%w: 请先准备并检查待审快照，再携带该快照 SHA 批准", ErrConflict)
	}
	unlock := service.lockExecution(id)
	defer unlock()
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if expectedRevision < 1 || expectedRevision != current.ExecutionRevision {
		return Requirement{}, fmt.Errorf("%w: 需求修订已变化，请重新检查当前产物后 Review", ErrConflict)
	}
	if err := stageApproval(&current, expectedSHA); err != nil {
		return Requirement{}, err
	}
	if current.ReviewSummary == summary && current.ReviewedRevision == current.ExecutionRevision &&
		current.ReviewedCommitSHA == expectedSHA && (current.Status == StatusReview || current.Status == StatusDone) {
		if !hasSourceReceipt(current) {
			if err := service.verifyContributors(ctx, &current, -1); err != nil {
				return Requirement{}, err
			}
		}
		return current, nil
	}
	if err := service.requireReviewable(ctx, current, expectedRevision); err != nil {
		return Requirement{}, err
	}
	candidate := current.ReviewSnapshot
	if candidate == nil || candidate.CommitSHA != expectedSHA || candidate.Revision != current.ExecutionRevision ||
		candidate.TreeSHA == "" || candidate.CreatedAt == 0 {
		return Requirement{}, fmt.Errorf("%w: 待审快照已变化或失效，请检查当前固定版本后重新 Review", ErrConflict)
	}
	message = strings.TrimSpace(message)
	if message != "" && message != candidate.Message {
		return Requirement{}, fmt.Errorf("%w: 快照说明已变化，请重新准备待审快照", ErrConflict)
	}
	current.ReviewSummary, current.ReviewedAt, current.ReviewedRevision = summary, service.Now(), current.ExecutionRevision
	current.ReviewedCommitSHA, current.ReviewedCommitMode = candidate.CommitSHA, candidate.Mode
	current.CommitMessage, current.CommitError = candidate.Message, ""
	current.UpdatedAt = service.Now()
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: "review.approved",
		Message: summary + "\n验收快照：" + current.ReviewedCommitSHA, At: current.ReviewedAt,
		StepIndex: -1, Revision: current.ExecutionRevision, Actor: "reviewer", Progress: current.Progress}
	if err := service.store.SaveRequirementWithEvent(ctx, current, event); err != nil {
		return Requirement{}, err
	}
	service.Notify()
	return current, nil
}

// Submit closes the approved immutable checkpoint. The next requirement checks
// that the live workspace still matches the latest accepted tree.
func (service *Service) Submit(ctx context.Context, id, message string) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if current.Status == StatusDone {
		return current, nil
	}
	if err := service.requireReviewable(ctx, current, current.ExecutionRevision); err != nil {
		return Requirement{}, err
	}
	if err := stageApproval(&current, current.ReviewedCommitSHA); err != nil {
		return Requirement{}, err
	}
	if current.ReviewedAt == 0 || current.ReviewedRevision != current.ExecutionRevision ||
		current.ReviewSummary == "" || current.ReviewedCommitSHA == "" ||
		current.ReviewSnapshot == nil || current.ReviewSnapshot.CommitSHA != current.ReviewedCommitSHA {
		return Requirement{}, fmt.Errorf("%w: 缺少当前修订的审核结论和固定快照", ErrConflict)
	}
	message = strings.TrimSpace(message)
	if message != "" && message != current.CommitMessage {
		return Requirement{}, fmt.Errorf("%w: 快照说明与审核版本不一致，请重新 Review", ErrConflict)
	}
	now := service.Now()
	current.Status, current.CommitSHA, current.CommitMode = StatusDone, current.ReviewedCommitSHA, current.ReviewedCommitMode
	current.CommitError, current.LastError = "", ""
	current.SubmittedAt, current.CompletedAt, current.UpdatedAt = now, now, now
	current.Progress, current.ProgressNote, current.CurrentAction, current.NextAction = 100, "已保存本轮验收快照", "验收完成", ""
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: "submitted", Message: "验收快照已保存：" + current.CommitSHA,
		At: now, StepIndex: -1, Revision: current.ExecutionRevision, Actor: "system", Progress: 100}
	if err := service.store.SaveRequirementWithEvent(ctx, current, event); err != nil {
		return Requirement{}, err
	}
	service.Notify()
	return current, nil
}

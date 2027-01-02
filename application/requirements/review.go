package requirements

import (
	"context"
	"fmt"
	"strings"
)

// ReviewSubmission binds a human verdict to the exact frozen candidate. New
// clients also pin the card version; older ones already supply revision + SHA.
type ReviewSubmission struct {
	Message             string `json:"message"`
	ReviewSummary       string `json:"reviewSummary"`
	ExpectedSnapshotSHA string `json:"expectedSnapshotSha"`
	ExpectedRevision    int    `json:"expectedRevision"`
	ExpectedUpdatedAt   *int64 `json:"expectedUpdatedAt,omitempty"`
	ActorSource         string `json:"actorSource,omitempty"`
}

// SubmitReview persists approval and completion in one versioned transaction.
// Neither another reviewer nor an interrupted request can split the two events.
func (s *Service) SubmitReview(ctx context.Context, id string, in ReviewSubmission) (Requirement, error) {
	return s.saveReview(ctx, id, &in, in.Message, true)
}

// RecordReview and Submit retain the separate, legacy application operations.
func (s *Service) RecordReview(ctx context.Context, id, summary string, expectedRevision int, message string, expectedSnapshotSHAs ...string) (Requirement, error) {
	in := ReviewSubmission{ReviewSummary: summary, ExpectedRevision: expectedRevision}
	if len(expectedSnapshotSHAs) == 1 {
		in.ExpectedSnapshotSHA = expectedSnapshotSHAs[0]
	}
	return s.saveReview(ctx, id, &in, message, false)
}

func (s *Service) Submit(ctx context.Context, id, message string) (Requirement, error) {
	return s.saveReview(ctx, id, nil, message, true)
}

func (s *Service) saveReview(ctx context.Context, id string, in *ReviewSubmission, message string, finish bool) (Requirement, error) {
	unlock := s.lockExecution(id)
	defer unlock()
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	current, err := s.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	version := current.UpdatedAt
	candidate := current.ReviewSnapshot
	summary, sha := current.ReviewSummary, current.ReviewedCommitSHA
	if in != nil {
		summary, sha = strings.TrimSpace(in.ReviewSummary), strings.TrimSpace(in.ExpectedSnapshotSHA)
		if n := len([]rune(summary)); n < 20 || n > 20000 {
			return Requirement{}, fmt.Errorf("%w: Review 结论需 20–20000 字，说明改动检查、实际验证结果和遗留风险", ErrInvalid)
		}
		if in.ExpectedUpdatedAt != nil && *in.ExpectedUpdatedAt <= 0 {
			return Requirement{}, ErrEditConflict
		}
		if in.ExpectedRevision < 1 || in.ExpectedRevision != current.ExecutionRevision {
			return Requirement{}, fmt.Errorf("%w: 需求修订已变化，请重新检查当前产物后 Review", ErrConflict)
		}
	}
	if candidate == nil || sha == "" || candidate.CommitSHA != sha || candidate.Revision != current.ExecutionRevision || candidate.TreeSHA == "" || candidate.CreatedAt <= 0 {
		return Requirement{}, fmt.Errorf("%w: 待审快照已变化或失效，请检查当前固定版本后重新 Review", ErrConflict)
	}
	message = strings.TrimSpace(message)
	strict := in != nil && in.ExpectedUpdatedAt != nil
	if (strict || message != "") && message != candidate.Message {
		return Requirement{}, fmt.Errorf("%w: 快照说明已变化，请重新准备待审快照", ErrConflict)
	}
	if err := stageApproval(&current, sha); err != nil {
		return Requirement{}, err
	}
	// A terminal retry may carry the old version, but it must describe the very
	// same approval. Never replace a persisted verdict on a partially closed card.
	approved := current.ReviewedAt > 0 && current.ReviewedRevision == current.ExecutionRevision &&
		current.ReviewedCommitSHA == sha && current.ReviewSummary == summary && summary != "" &&
		current.CommitMessage == candidate.Message && current.ReviewedCommitMode == candidate.Mode
	if current.Status == StatusDone {
		if !approved || current.CommitSHA != sha || current.SubmittedAt <= 0 {
			return Requirement{}, fmt.Errorf("%w: 需求已完成，验收回执与本次提交不符", ErrConflict)
		}
		if !hasSourceReceipt(current) {
			if err := s.verifyContributors(ctx, &current, -1); err != nil {
				return Requirement{}, err
			}
		}
		return current, nil
	}
	if in != nil && in.ExpectedUpdatedAt != nil && *in.ExpectedUpdatedAt != version {
		return Requirement{}, ErrEditConflict
	}
	hasReview := current.ReviewedAt != 0 || current.ReviewedCommitSHA != "" || current.ReviewSummary != "" || current.ReviewedRevision != 0
	if !approved && (in == nil || hasReview) {
		return Requirement{}, fmt.Errorf("%w: 当前修订缺少匹配的审核结论，请核对原验收记录", ErrConflict)
	}
	if err := s.requireReviewable(ctx, current, current.ExecutionRevision); err != nil {
		return Requirement{}, err
	}
	actorSource := ActorSourceFromContext(ctx)
	if in != nil && strings.TrimSpace(in.ActorSource) != "" {
		actorSource = strings.TrimSpace(in.ActorSource)
	}
	reviewRunID := approvedReviewRunID(current)
	events := make([]Event, 0, 2)
	if !approved {
		events = append(events, s.approveCandidate(&current, summary, actorSource, reviewRunID))
	}
	if finish {
		events = append(events, s.closeCandidate(&current, actorSource, reviewRunID))
	}
	if len(events) == 0 {
		return current, nil
	}
	if err := s.store.SaveRequirementEdit(ctx, current, version, events[0], events[1:]...); err != nil {
		return Requirement{}, err
	}
	s.Notify()
	return current, nil
}

func (s *Service) approveCandidate(current *Requirement, summary, actorSource, reviewRunID string) Event {
	candidate := current.ReviewSnapshot
	current.ReviewSummary, current.ReviewedAt, current.ReviewedRevision = summary, max(s.Now(), current.UpdatedAt+1, candidate.CreatedAt), current.ExecutionRevision
	current.ReviewedCommitSHA, current.ReviewedCommitMode = candidate.CommitSHA, candidate.Mode
	current.CommitMessage, current.CommitError = candidate.Message, ""
	current.UpdatedAt = current.ReviewedAt
	return Event{ID: s.newID("evt"), RequirementID: current.ID, Kind: "review.approved",
		Message: summary + "\n验收快照：" + current.ReviewedCommitSHA, At: current.ReviewedAt,
		StepIndex: -1, Revision: current.ExecutionRevision, Actor: "reviewer", ActorSource: actorSource, ReviewRunID: reviewRunID, Progress: current.Progress}
}

func (s *Service) closeCandidate(current *Requirement, actorSource, reviewRunID string) Event {
	now := max(s.Now(), current.UpdatedAt+1, current.ReviewedAt)
	current.Status, current.CommitSHA, current.CommitMode = StatusDone, current.ReviewedCommitSHA, current.ReviewedCommitMode
	current.CommitError, current.LastError = "", ""
	current.SubmittedAt, current.CompletedAt, current.UpdatedAt = now, now, now
	current.Progress, current.ProgressNote, current.CurrentAction, current.NextAction = 100, "已保存本轮验收快照", "验收完成", ""
	return Event{ID: s.newID("evt"), RequirementID: current.ID, Kind: "submitted", Message: "验收快照已保存：" + current.CommitSHA,
		At: now, StepIndex: -1, Revision: current.ExecutionRevision, Actor: "system", ActorSource: actorSource, ReviewRunID: reviewRunID, Progress: 100}
}

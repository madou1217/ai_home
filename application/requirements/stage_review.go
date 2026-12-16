package requirements

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// A completed Do already owns a checkpoint. Reading it is a separate capability
// from taking a new one: a missing object must never fall back to live files.
type stageSnapshotReader interface {
	DescribeReviewSnapshot(context.Context, Requirement, string, string) (ReviewSnapshot, error)
}

// Walk only the current revision's review attempts, including pauses and retries.
// Every attempt must lead back to the exact Do turn that supplied the outputs.
func (item *Requirement) reviewSource() (*StageRun, error) {
	var candidate string
	if item.ReviewSnapshot != nil {
		candidate = item.ReviewSnapshot.CommitSHA
	}
	do := reviewDo(item.StageRuns, item.ActiveStageRunID, item.ExecutionRevision, candidate)
	if do == nil || do.SessionID != item.SessionID || do.TurnID != item.TurnID {
		return nil, fmt.Errorf("%w: 当前修订缺少与执行轮次匹配的 Do 出口快照", ErrConflict)
	}
	return do, nil
}

// Both live and historical reviews must trace to their own completed Do.
// The current card's SessionID/TurnID only apply to the live revision.
func reviewDo(runs []StageRun, parent string, revision int, candidate string) *StageRun {
	for i := len(runs) - 1; i >= 0; i-- {
		run := &runs[i]
		if parent == "" || run.ID != parent || run.Revision != revision ||
			run.InputBoundaryParent != run.BoundaryParent || run.BoundaryParent != runs[len(runs)-1].BoundaryParent {
			break
		}
		if run.Stage == "do" {
			if run.Status == "completed" && run.ControlIntent == "" && run.SessionID != "" &&
				run.TurnID != "" && run.BoundaryTurnID == run.TurnID && publicationSHA.MatchString(run.BoundarySHA) {
				return run
			}
			break
		}
		if run.Stage != "review" || candidate == "" || run.CandidateSHA != candidate ||
			run.InputBoundarySHA != candidate || run.BoundarySHA != candidate {
			break
		}
		parent = run.ParentRunID
	}
	return nil
}

func (item *Requirement) checkReviewSource() error {
	do, err := item.reviewSource()
	if err != nil {
		return err
	}
	candidate := item.ReviewSnapshot
	// An empty boundary parent denotes the first requirement in a workspace.
	// Its Git parent can still be the repository's HEAD at checkpoint time.
	if candidate == nil || candidate.CreatedAt <= 0 || candidate.Revision != do.Revision || candidate.CommitSHA != do.BoundarySHA ||
		!publicationSHA.MatchString(candidate.TreeSHA) || do.BoundaryParent != "" && candidate.BaseSHA != do.BoundaryParent {
		return fmt.Errorf("%w: 审核候选与当前 Do 出口或验收基线不一致", ErrConflict)
	}
	return nil
}

func (s *Service) readDoSnapshot(ctx context.Context, item Requirement, base string) (ReviewSnapshot, error) {
	do, err := item.reviewSource()
	if err != nil {
		return ReviewSnapshot{}, err
	}
	if do.ID != item.ActiveStageRunID || do.BoundaryParent != base {
		return ReviewSnapshot{}, fmt.Errorf("%w: 工作区验收基线或 Do 出口已变化", ErrConflict)
	}
	reader, ok := s.submitter.(stageSnapshotReader)
	if !ok {
		return ReviewSnapshot{}, fmt.Errorf("%w: 无法读取已固定的 Do 快照", ErrUnavailable)
	}
	candidate, err := reader.DescribeReviewSnapshot(ctx, item, do.BoundarySHA, base)
	if err != nil {
		return ReviewSnapshot{}, err
	}
	if err := s.verifyStageWorkspace(ctx, item, do.BoundarySHA); err != nil {
		return ReviewSnapshot{}, fmt.Errorf("核对 Do 出口失败，未采纳现场变更：%w", err)
	}
	return candidate, nil
}

// A terminal Do/Review has no live turn to interrupt. Preserve that run and the
// frozen evidence, but do not leave a failed handoff reserving the workspace.
// A blocked card can be archived without approving or publishing its contents.
func (s *Service) blockReviewHandoff(ctx context.Context, before Requirement, cause error) error {
	if !errors.Is(cause, ErrConflict) {
		return cause
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	item, err := s.store.GetRequirement(persist, before.ID)
	if err != nil {
		return err
	}
	r := item.activeRun()
	if !sameDispatchSnapshot(item, before) || item.Status != StatusReview || r == nil || r.Status != "completed" ||
		r.ControlIntent != "" || (r.Stage != "do" && r.Stage != "review") || item.ReviewedAt != before.ReviewedAt ||
		!reflect.DeepEqual(item.ReviewSnapshot, before.ReviewSnapshot) || !reflect.DeepEqual(r, before.activeRun()) {
		return cause
	}
	item.Status, item.LastError = StatusBlocked, cause.Error()
	item.CurrentAction, item.NextAction = "独立审核交接受阻", "核对 Do 出口及验收基线；无法安全交接时请归档并建立后续需求"
	item.ProgressNote, item.UpdatedAt = item.CurrentAction, max(s.Now(), item.UpdatedAt+1)
	event := Event{ID: s.newID("evt"), RequirementID: item.ID, Kind: "review.handoff.blocked", Actor: "scheduler",
		Message: item.LastError, At: item.UpdatedAt, StageRunID: r.ID, TurnID: r.TurnID,
		Revision: item.ExecutionRevision, StepIndex: -1, Progress: item.Progress}
	if err := s.store.SaveRequirementWithEvent(persist, item, event); err != nil {
		return err
	}
	s.Notify()
	return cause
}

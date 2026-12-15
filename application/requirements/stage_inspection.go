package requirements

import (
	"context"
	"errors"
	"fmt"
)

// StageEvidenceInspection is a point-in-time view, not a stored receipt. Bind
// even a negative answer to the exact card and completed Do or Review shown.
type StageEvidenceInspection struct {
	RequirementID string           `json:"requirementId"`
	Revision      int              `json:"executionRevision"`
	UpdatedAt     int64            `json:"updatedAt"`
	StageRunID    string           `json:"stageRunId"`
	TurnID        string           `json:"turnId"`
	CandidateSHA  string           `json:"candidateSha,omitempty"`
	StepIssues    []StageStepIssue `json:"stepIssues,omitempty"`
	Truncated     bool             `json:"truncated,omitempty"`
}

// Each step reports its first failure. Only a contributor matched to the
// original step event gets a link. Never parse localized errors for an ID.
type StageStepIssue struct {
	StepIndex  int    `json:"stepIndex"`
	StageRunID string `json:"stageRunId,omitempty"`
	Field      string `json:"field,omitempty"`
}

func (v *StageEvidenceInspection) addStep(index int, err error) bool {
	if len(v.StepIssues) >= 32 {
		v.Truncated = true
		return false
	}
	issue := StageStepIssue{StepIndex: index}
	var gap *stageIdentityGap
	if errors.As(err, &gap) {
		issue.StageRunID, issue.Field = gap.runID, gap.field
	}
	v.StepIssues = append(v.StepIssues, issue)
	return true
}

// InspectStageEvidence rechecks stored identities even for archived receipts.
// It does not issue an approval, inspect Git or authorize another dispatch.
func (s *Service) InspectStageEvidence(ctx context.Context, id string) (int, error) {
	view, err := s.InspectStageEvidenceDetails(ctx, id)
	return view.Revision, err
}

// InspectStageEvidenceDetails checks one snapshot with the same gates used by
// the workflow. Additional step failures are diagnostic only.
func (s *Service) InspectStageEvidenceDetails(ctx context.Context, id string) (StageEvidenceInspection, error) {
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	var view StageEvidenceInspection
	item, err := s.store.GetRequirement(ctx, id)
	if err != nil {
		return view, err
	}
	r := item.activeRun()
	if item.ID != id || item.Workflow == nil || r == nil || (r.Stage != "do" && r.Stage != "review") || r.Status != "completed" || item.OutcomePending() {
		return view, fmt.Errorf("%w: 当前没有可核对的已完成 Do 或 Review", ErrConflict)
	}
	if err = executionEvidence(item); err != nil {
		return view, err
	}
	view = StageEvidenceInspection{RequirementID: id, Revision: item.ExecutionRevision, UpdatedAt: item.UpdatedAt,
		StageRunID: r.ID, TurnID: r.TurnID, CandidateSHA: r.CandidateSHA}
	err = s.checkStageEvidence(ctx, &item, true, &view)
	return view, err
}

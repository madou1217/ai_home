package requirements

import (
	"context"
	"fmt"
	"time"
)

// A historical diagnostic, never a recovery receipt or an approval fact.
type HistoricalToolEvidence struct {
	RequirementID   string `json:"requirementId"`
	StageRunID      string `json:"stageRunId"`
	Revision        int    `json:"revision"`
	TurnID          string `json:"turnId"`
	Cursor          int64  `json:"cursor"`
	UnknownCount    int    `json:"unknownCount"`
	FirstUnknownSeq int64  `json:"firstUnknownSeq"`
	Pending         bool   `json:"pending"`
	TerminalUnknown bool   `json:"terminalUnknown"`
	// Only a read-time comparison when the frozen observation has no model.
	// It must not change the observation, controls or release evidence.
	ModelCheck string `json:"modelCheck,omitempty"`
	// Absent when a comparison was not possible, never assume zero gaps.
	ShellComparison *HistoricalShellComparison `json:"shellComparison,omitempty"`
}

// Only native command completion records missing entirely from the original
// timeline. This is not an exit-status count or evidence that a retry is safe.
type HistoricalShellComparison struct {
	NativeCompleted      int `json:"nativeCompleted"`
	Missing              int `json:"missing"`
	MissingAfterTerminal int `json:"missingAfterTerminal"`
}

type historicalToolReader interface {
	ReadHistoricalTools(context.Context, Requirement, StageRun) (HistoricalToolEvidence, error)
}

// InspectHistoricalTools is opt-in and scoped to one sealed, superseded Do.
// A missing model on an old observation is not repaired by this lookup.
func (s *Service) InspectHistoricalTools(ctx context.Context, id, runID string) (HistoricalToolEvidence, error) {
	var empty HistoricalToolEvidence
	reader, ok := s.stageRuntime.(historicalToolReader)
	if !ok {
		return empty, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	item, err := s.store.GetRequirement(ctx, id)
	if err != nil {
		return empty, err
	}
	index := -1
	for i := range item.StageRuns {
		if item.StageRuns[i].ID == runID {
			if index >= 0 {
				return empty, fmt.Errorf("%w: 阶段运行标识重复", ErrConflict)
			}
			index = i
		}
	}
	if index < 0 {
		return empty, ErrNotFound
	}
	r := item.StageRuns[index]
	if item.ID != id || item.Workflow == nil || r.ID == item.ActiveStageRunID || r.Revision < 1 || r.Revision > item.ExecutionRevision || r.Stage != "do" ||
		r.Status != "paused" && r.Status != "failed" || r.ControlIntent != "" || r.Unconfirmed != nil || r.Recovery != nil || r.DeferredLoopID != "" ||
		r.SessionID == "" || r.TurnID == "" || r.NativeThreadID == "" || r.Cursor < 1 || r.BoundarySHA == "" || r.BoundaryTurnID != r.TurnID ||
		r.Requested.Provider != "codex" || r.Observed == nil || r.Observed.Provider != r.Requested.Provider || r.Observed.AccountRef != r.Requested.AccountRef {
		return empty, fmt.Errorf("%w: 仅可核对已封存的历史暂停或失败执行", ErrConflict)
	}
	if _, err = item.sessionOriginAt(index); err != nil {
		return empty, err
	}
	result, err := reader.ReadHistoricalTools(ctx, item, r)
	if err != nil {
		return empty, err
	}
	result.RequirementID, result.StageRunID, result.Revision, result.TurnID, result.Cursor = id, r.ID, r.Revision, r.TurnID, r.Cursor
	return result, nil
}

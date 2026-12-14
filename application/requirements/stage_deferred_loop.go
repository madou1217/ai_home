package requirements

import (
	"context"
	"fmt"
)

// A manual pause, a recovery-only marker or an ambiguous launch never creates
// this authorization. The original run stays active and reserves its workspace.
func (item *Requirement) pendingLoop(r *StageRun) bool {
	return r != nil && r.DeferredLoopID != "" && r.Stage == "do" && r.Status == "paused" && r.ControlIntent == "" &&
		item.Workflow != nil && item.Mode == ModeLoop && item.Status == StatusPaused && item.ActiveStageRunID == r.ID &&
		item.ExecutionRevision == r.Revision && item.LoopCount > 0 && item.LoopCount < LoopSafetyLimit &&
		item.SessionID != "" && item.SessionID == r.SessionID && item.TurnID != "" && item.TurnID == r.TurnID &&
		r.BoundarySHA != "" && r.BoundaryTurnID == r.TurnID && r.Requested == item.Workflow.Do
}

// A decision made by an older scheduler may target a blocked step. Keep
// its receipt and manual pause action, but do not consume it automatically.
func (item *Requirement) canResumeLoop(r *StageRun) bool {
	if !item.pendingLoop(r) {
		return false
	}
	_, runnable, _ := loopNextStep(item.Steps)
	return runnable
}

func (s *Service) resumeDeferredLoop(ctx context.Context, item Requirement, r StageRun) error {
	// Reuse resume's execution lock, stopped-turn proof, baseline check, capacity
	// and durable claim. Never submit a second command for a claimed attempt.
	_, _, err := s.ControlStage(ctx, item.ID, r.ID, "resume", StageControlInput{
		ExpectedRevision: r.Revision, RequestID: "scheduler:" + r.ID, autoLoopID: r.DeferredLoopID,
	})
	return err
}

func (s *Service) verifyDeferredLoop(ctx context.Context, item Requirement, r *StageRun, decision string) error {
	if !item.canResumeLoop(r) || r.DeferredLoopID != decision {
		return fmt.Errorf("%w: 自动续跑已撤回或轮次变更", ErrConflict)
	}
	ok, err := s.hasLoopEvent(ctx, item.ID, decision, "loop.continue")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: 缺少原始自动续跑决定", ErrConflict)
	}
	return s.checkStageAccount(ctx, r.Requested)
}

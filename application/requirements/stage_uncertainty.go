package requirements

import (
	"context"
	"fmt"
)

// A terminal lifecycle record is not a receipt for the work it initiated.
// Keep the last projected cursor separate from the evidence for this hold.
const StageOutcomeUnknown = "outcome_unknown"

type UnconfirmedOutcome struct {
	// A thread replacement may have completed between observations. Keep
	// this as evidence only, not as authority to address a different thread.
	NativeThreadID string `json:"nativeThreadId,omitempty"`
	EventID        string `json:"eventId"`
	RunID          string `json:"runId"`
	Seq            int64  `json:"seq"`
	Kind           string `json:"kind"`
	At             int64  `json:"at"`
}

func (item *Requirement) OutcomePending() bool {
	r := item.activeRun()
	return r != nil && r.Status == StageOutcomeUnknown
}

// Called under submitMu. Do not consume the unprojected tail, turn a pending
// interrupt into a successful stop, or create a checkpoint of a mutable tree.
func (s *Service) holdUnknownStage(ctx context.Context, item *Requirement, r *StageRun, obs StageObservation) error {
	proof := obs.Unconfirmed
	if proof == nil || proof.EventID == "" || proof.RunID == "" || proof.Seq <= 0 || proof.At <= 0 ||
		proof.Kind != "turn.failed" && proof.Kind != "turn.completed" && proof.Kind != "turn.interrupted" && proof.Kind != "run.lost" ||
		obs.SessionID == "" || obs.TurnID == "" || obs.Reason == "" {
		return fmt.Errorf("%w: 缺少匹配本阶段的未确认结果凭证", ErrConflict)
	}
	r.SessionID, r.TurnID = obs.SessionID, obs.TurnID
	if r.NativeThreadID == "" {
		r.NativeThreadID = proof.NativeThreadID
	}
	if r.Stage == "do" {
		item.SessionID, item.TurnID = r.SessionID, r.TurnID
	}
	r.Status, r.Unconfirmed, r.LastActivityAt = StageOutcomeUnknown, proof, proof.At
	r.ControlIntent, r.DeferredLoopID = "", ""
	r.CurrentAction = obs.Reason
	r.NextAction = "请核对原 Work 会话及实际变更。工作区已保留，不重试、不转交。"
	item.Status = StatusWaiting
	if err := s.saveStage(ctx, item, r, StageOutcomeUnknown, fmt.Sprintf("%s（%s #%d）", obs.Reason, proof.Kind, proof.Seq)); err != nil {
		return err
	}
	// Lower the admission limit before another claim can see the new hold.
	s.backoffLocked()
	s.liveStageTurns.Delete(r.ID)
	return nil
}

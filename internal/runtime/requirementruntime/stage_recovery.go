package requirementruntime

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

// This does not make an unknown turn eligible for VerifyStageStopped. Check
// the original session, model and held terminal again before inspecting it.
func (d *WorkDispatcher) VerifyLateFailures(ctx context.Context, item requirements.Requirement, r requirements.StageRun) (string, int, error) {
	c, err := d.stageChat()
	if err != nil {
		return "", 0, err
	}
	sess, cmd, err := d.stageRecords(ctx, c, item, r)
	if err != nil {
		return "", 0, err
	}
	if sess == nil || cmd == nil || sess.State != "idle" || sess.ActiveTurn != nil || r.Stage != "do" || r.Status != requirements.StageOutcomeUnknown || r.Unconfirmed == nil || len(r.Subagents) > 0 {
		return "", 0, fmt.Errorf("%w: 无法确认原会话归属或空闲状态", requirements.ErrConflict)
	}
	binding := sess.RuntimeBinding
	native := str(binding["stageNativeTurnId"])
	obs, _ := binding["requirementStageObserved"].(map[string]any)
	actual, spec := r.Observed, r.Requested
	if native == "" || binding["stageCanonicalTurnId"] != r.TurnID || obs["threadId"] != r.NativeThreadID || obs["turnId"] != r.TurnID ||
		actual == nil || actual.EvidenceSource == "" || actual.Provider != spec.Provider || actual.AccountRef != spec.AccountRef || obs["accountRef"] != spec.AccountRef ||
		actual.Model != spec.Model || obs["model"] != spec.Model || spec.Model == "" || actual.ReasoningEffort != spec.ReasoningEffort || obs["reasoningEffort"] != actual.ReasoningEffort ||
		obs["serviceTier"] != actual.ServiceTier || actual.ServiceTier != spec.ServiceTier && !(spec.ServiceTier == "fast" && actual.ServiceTier == "priority") ||
		actual.Sandbox == "" || obs["sandbox"] != actual.Sandbox || actual.ApprovalPolicy == "" || obs["approvalPolicy"] != actual.ApprovalPolicy ||
		d.stageRolloutModel(ctx, spec.AccountRef, obs, native) != spec.Model {
		return "", 0, fmt.Errorf("%w: 账号、模型、权限或原生轮次凭证不匹配", requirements.ErrConflict)
	}
	snap, err := c.Store().GetSnapshot(ctx, sess.SessionID)
	if err != nil {
		return "", 0, err
	}
	if snap == nil || len(snap.Queue) != 0 || len(snap.Interactions) != 0 {
		return "", 0, fmt.Errorf("%w: 存在未决队列或交互", requirements.ErrConflict)
	}
	event, err := stageTerminal(ctx, c, sess, cmd, &chatruntime.StageSnapshot{
		SessionID: snap.SessionID, ThroughSeq: snap.ThroughSeq, ActiveTurn: snap.ActiveTurn, FailedTurn: snap.FailedTurn,
	})
	if err != nil {
		return "", 0, err
	}
	held, err := unconfirmedStage(sess, event.EventEnvelope)
	if err != nil || event.Type != "turn.failed" || event.Payload["outcomeUnknown"] != true || held.Unconfirmed == nil || *held.Unconfirmed != *r.Unconfirmed {
		return "", 0, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
	}
	n, err := c.InspectLateStageFailures(ctx, sess, cmd, event.EventEnvelope)
	if err != nil || n < 1 {
		return "", 0, fmt.Errorf("%w: 未确认原生失败回执或后台静止，继续保留工作区", requirements.ErrConflict)
	}
	return native, n, nil
}

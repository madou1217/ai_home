package requirementruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

// Keep the initial read and the actor's post-RPC recheck consistent. Do not
// propagate raw SQLite or driver messages through the management API.
func heldInspectionError(err error) error {
	if issue, ok := chatruntime.AsRuntimeError(err); ok {
		switch issue.Code {
		case "requirement_stage_read_unavailable":
			return requirements.ErrStageEvidenceUnavailable
		case "requirement_stage_pending_work":
			return fmt.Errorf("%w: 存在未决队列或交互", requirements.ErrConflict)
		case "chat_session_not_found", "chat_session_identity_mismatch":
			return fmt.Errorf("%w: 原会话归属或待核对事件已变化", requirements.ErrConflict)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return requirements.ErrStageEvidenceUnavailable
	}
	return fmt.Errorf("%w: 未确认原生回执或后台静止，继续保留工作区", requirements.ErrConflict)
}

// This does not make an unknown turn eligible for VerifyStageStopped. Check
// the original session, model and held terminal again before inspecting it.
func (d *WorkDispatcher) VerifyHeldStage(ctx context.Context, item requirements.Requirement, r requirements.StageRun) (string, requirements.StageRecoveryEvidence, error) {
	var empty requirements.StageRecoveryEvidence
	c, err := d.stageChat()
	if err != nil {
		return "", empty, err
	}
	sess, cmd, err := d.stageRecords(ctx, c, item, r)
	if err != nil {
		if !errors.Is(err, requirements.ErrConflict) {
			return "", empty, requirements.ErrStageEvidenceUnavailable
		}
		return "", empty, err
	}
	if sess == nil || cmd == nil || sess.State != "idle" || sess.ActiveTurn != nil || r.Stage != "do" || r.Status != requirements.StageOutcomeUnknown || r.Unconfirmed == nil || len(r.Subagents) > 0 {
		return "", empty, fmt.Errorf("%w: 无法确认原会话归属或空闲状态", requirements.ErrConflict)
	}
	binding := sess.RuntimeBinding
	native, _ := binding["stageNativeTurnId"].(string)
	obs, _ := binding["requirementStageObserved"].(map[string]any)
	actual, spec := r.Observed, r.Requested
	if native == "" || strings.TrimSpace(native) != native || binding["stageCanonicalTurnId"] != r.TurnID || obs["threadId"] != r.NativeThreadID || obs["turnId"] != r.TurnID ||
		actual == nil || actual.EvidenceSource == "" || actual.Provider != spec.Provider || actual.AccountRef != spec.AccountRef || obs["accountRef"] != spec.AccountRef ||
		actual.Model != spec.Model || obs["model"] != spec.Model || spec.Model == "" || actual.ReasoningEffort != spec.ReasoningEffort || obs["reasoningEffort"] != actual.ReasoningEffort ||
		obs["serviceTier"] != actual.ServiceTier || actual.ServiceTier != spec.ServiceTier && !(spec.ServiceTier == "fast" && actual.ServiceTier == "priority") ||
		actual.Sandbox == "" || obs["sandbox"] != actual.Sandbox || actual.ApprovalPolicy == "" || obs["approvalPolicy"] != actual.ApprovalPolicy {
		return "", empty, fmt.Errorf("%w: 账号、模型、权限或原生轮次凭证不匹配", requirements.ErrConflict)
	}
	snap, err := c.UnderlyingStore().ReadHeldStageSnapshot(ctx, sess)
	if err != nil {
		return "", empty, heldInspectionError(err)
	}
	event, err := readStageTerminal(ctx, c, sess, cmd, snap, true)
	if err != nil {
		return "", empty, err
	}
	held, err := unconfirmedStage(sess, event.EventEnvelope)
	if err != nil || event.Type != "turn.failed" || event.Payload["outcomeUnknown"] != true || held.Unconfirmed == nil || *held.Unconfirmed != *r.Unconfirmed {
		return "", empty, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
	}
	claim := chatruntime.StageHold{EventEnvelope: event.EventEnvelope}
	failure, _ := event.Payload["error"].(map[string]any)
	if failure["code"] == "stage_projection_timeout" || failure["code"] == "stage_projection_busy" {
		if r.Generation > 1 {
			// stageRecords has checked the entire continuation chain.
			parent := item.StageRuns[len(item.StageRuns)-2]
			if parent.Cursor != cmd.AcceptedSeq || parent.NativeThreadID != r.NativeThreadID || parent.BoundarySHA != r.InputBoundarySHA ||
				parent.BoundaryTurnID != parent.TurnID || parent.BoundaryParent != r.InputBoundaryParent {
				return "", empty, fmt.Errorf("%w: 上轮交接或线程不一致", requirements.ErrConflict)
			}
			claim.ParentTurn = parent.TurnID
		}
		file, err := d.boundStageFile(spec.AccountRef, obs)
		if err == requirements.ErrStageEvidenceUnavailable {
			return "", empty, err
		}
		if err != nil {
			return "", empty, fmt.Errorf("%w: 原生记录路径不属于该阶段账号", requirements.ErrConflict)
		}
		defer file.Close()
		target := codexrollout.HistoricalTurn{ThreadID: r.NativeThreadID, TurnID: native, Cwd: item.WorkspacePath, Terminal: event.Type, NotBefore: r.CreatedAt, NotAfter: time.Now().UnixMilli()}
		claim.Projection = target.ReadClosedProjection(ctx, file, actual.Model, actual.ReasoningEffort, actual.ServiceTier, actual.ApprovalPolicy)
		if claim.Projection == nil || claim.Projection.CompletedAt <= event.At {
			return "", empty, fmt.Errorf("%w: 未核实写入失败后的完整原生轮次和命令回执", requirements.ErrConflict)
		}
	} else if _, err := d.closedStageModel(ctx, sess, r, event.EventEnvelope); err != nil {
		if err == requirements.ErrStageEvidenceUnavailable {
			return "", empty, err
		}
		return "", empty, fmt.Errorf("%w: 原生失败轮次的模型凭证缺失或不匹配", requirements.ErrConflict)
	}
	n, err := c.InspectHeldStage(ctx, sess, cmd, claim)
	if err != nil || n < 1 {
		return "", empty, heldInspectionError(err)
	}
	if p := claim.Projection; p != nil {
		return native, requirements.StageRecoveryEvidence{Projection: &requirements.ProjectionRecovery{
			NativeCommands: len(p.Commands), NativeCalls: p.Calls, MissingCommands: n, CompletedAt: p.CompletedAt, Digest: p.Digest,
		}}, nil
	}
	return native, requirements.StageRecoveryEvidence{FailedCommands: n}, nil
}

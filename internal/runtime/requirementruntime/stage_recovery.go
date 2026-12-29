package requirementruntime

import (
	"context"
	"encoding/hex"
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

// Only a local chat service implements the projection checks below. This
// reports implementation support, without probing accounts or loading actors.
func (d *WorkDispatcher) SupportsProjectionRecovery() bool {
	if d == nil {
		return false
	}
	_, err := d.stageChat()
	return err == nil
}

func (d *WorkDispatcher) SupportsPlanRecovery() bool {
	return d != nil && d.HostHomeDir != "" && d.SupportsProjectionRecovery()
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
	if sess == nil || cmd == nil || sess.State != "idle" || sess.ActiveTurn != nil || r.Stage != "do" && r.Stage != "plan" || r.Status != requirements.StageOutcomeUnknown || r.Unconfirmed == nil || len(r.Subagents) > 0 {
		return "", empty, fmt.Errorf("%w: 无法确认原会话归属或空闲状态", requirements.ErrConflict)
	}
	binding := sess.RuntimeBinding
	native, _ := binding["stageNativeTurnId"].(string)
	obs, _ := binding["requirementStageObserved"].(map[string]any)
	actual, spec := r.Observed, r.Requested
	planLostUnanchored := r.Stage == "plan" && r.Observed == nil && r.NativeThreadID == "" &&
		r.Unconfirmed != nil && r.Unconfirmed.Kind == "run.lost" && r.Unconfirmed.NativeThreadID == ""
	if planLostUnanchored {
		thread, _ := obs["threadId"].(string)
		network, netSet := obs["networkAccess"].(bool)
		if spec.AccountRef == "" || spec.Model == "" || spec.ReasoningEffort == "" || spec.ServiceTier == "" ||
			thread == "" || thread != str(binding["nativeSessionId"]) || obs["turnId"] != r.TurnID || binding["stageCanonicalTurnId"] == r.TurnID ||
			obs["accountRef"] != spec.AccountRef || obs["model"] != spec.Model || obs["reasoningEffort"] != spec.ReasoningEffort ||
			(obs["serviceTier"] != spec.ServiceTier && !(spec.ServiceTier == "default" && (obs["serviceTier"] == nil || obs["serviceTier"] == ""))) ||
			obs["sandbox"] != "readOnly" || obs["approvalPolicy"] != "never" || !netSet || network {
			return "", empty, fmt.Errorf("%w: 账号、模型、权限或原生轮次凭证不匹配", requirements.ErrConflict)
		}
	} else if native == "" || strings.TrimSpace(native) != native || binding["stageCanonicalTurnId"] != r.TurnID || obs["threadId"] != r.NativeThreadID || obs["turnId"] != r.TurnID ||
		!matchesRecordedStage(r, obs) {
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
	if err != nil || held.Unconfirmed == nil || *held.Unconfirmed != *r.Unconfirmed {
		return "", empty, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
	}
	if r.Unconfirmed.Kind == "run.lost" {
		if (r.Stage != "do" && !planLostUnanchored) || event.Type != "run.lost" {
			return "", empty, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
		}
		if planLostUnanchored {
			return "", requirements.StageRecoveryEvidence{LostRun: &requirements.LostRunRecovery{}}, nil
		}
		return native, requirements.StageRecoveryEvidence{LostRun: &requirements.LostRunRecovery{}}, nil
	}
	if r.Unconfirmed.Kind == "turn.interrupted" {
		if event.Type != "turn.interrupted" {
			return "", empty, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
		}
		if r.Stage == "plan" {
			if actual.Sandbox != "readOnly" || actual.ApprovalPolicy != "never" || actual.NetworkAccess == nil || *actual.NetworkAccess {
				return "", empty, fmt.Errorf("%w: 只读规划权限证据不匹配，不能恢复", requirements.ErrConflict)
			}
		} else if r.Stage != "do" {
			return "", empty, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
		}
		return native, requirements.StageRecoveryEvidence{LostRun: &requirements.LostRunRecovery{}}, nil
	}
	if event.Type != "turn.failed" || event.Payload["outcomeUnknown"] != true {
		return "", empty, fmt.Errorf("%w: 待核对事件与原生终态不匹配", requirements.ErrConflict)
	}
	claim := chatruntime.StageHold{EventEnvelope: event.EventEnvelope}
	failure, _ := event.Payload["error"].(map[string]any)
	runtimeAbort := failure["code"] == "codex_tool_order_capacity" || failure["code"] == "codex_app_server_notification_overflow"
	claim.RuntimeAbort = runtimeAbort
	projection := failure["code"] == "stage_projection_timeout" || failure["code"] == "stage_projection_busy"
	if r.Stage == "plan" && (!projection || r.Attempt < 1 || r.Generation < 1 || actual.Sandbox != "readOnly" || actual.ApprovalPolicy != "never" || actual.NetworkAccess == nil || *actual.NetworkAccess) {
		return "", empty, requirements.ErrConflict
	}
	if projection {
		if r.Generation > 1 {
			// stageRecords has checked the entire continuation chain.
			parent := item.StageRuns[len(item.StageRuns)-2]
			if r.Stage == "plan" {
				if parent.NativeThreadID != r.NativeThreadID || parent.NativeThreadID == "" {
					return "", empty, fmt.Errorf("%w: 上轮交接或线程不一致", requirements.ErrConflict)
				}
			} else if parent.Cursor != cmd.AcceptedSeq || parent.NativeThreadID != r.NativeThreadID || parent.BoundarySHA != r.InputBoundarySHA ||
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
		if r.Stage == "plan" {
			claim.Projection, err = target.ReadClosedPlan(ctx, file, actual.Model, actual.ReasoningEffort, actual.ServiceTier, d.planDenialLookup(str(obs["codexHome"])))
		} else {
			claim.Projection, err = target.ReadClosedProjection(ctx, file, actual.Model, actual.ReasoningEffort, actual.ServiceTier, actual.ApprovalPolicy)
		}
		if err != nil && !errors.Is(err, codexrollout.ErrStageContext) {
			return "", empty, requirements.ErrStageEvidenceUnavailable
		}
		if err != nil || claim.Projection == nil || claim.Projection.CompletedAt == event.At || r.Stage != "plan" && claim.Projection.CompletedAt < event.At {
			// A writing Do run can lose its native terminal during a server-side
			// projection timeout/restart. Native history is incomplete, so keep
			// the workspace as an explicitly operator-reviewed lost run instead
			// of claiming a verified projection. A fresh read-only Plan whose
			// native turn was interrupted by a restart also has no closed draft;
			// it may be handed off only as an operator-reviewed lost run, never
			// as a verified plan.
			if projection && (r.Stage == "do" || r.Stage == "plan") {
				return native, requirements.StageRecoveryEvidence{LostRun: &requirements.LostRunRecovery{}}, nil
			}
			return "", empty, fmt.Errorf("%w: 未核实写入失败对应的完整原生轮次和命令回执", requirements.ErrConflict)
		}
	} else if _, err := d.closedStageModel(ctx, sess, r, event.EventEnvelope); err != nil {
		if err == requirements.ErrStageEvidenceUnavailable {
			return "", empty, err
		}
		return "", empty, fmt.Errorf("%w: 原生失败轮次的模型凭证缺失或不匹配", requirements.ErrConflict)
	}
	n, err := c.InspectHeldStage(ctx, sess, cmd, claim)
	if err != nil || n < 0 || n == 0 && r.Stage != "plan" && !runtimeAbort {
		// A fresh read-only Plan may close natively after the timeline write
		// failed, yet its partial timeline cannot be reconciled. It has no
		// workspace or network authority, so preserve it as an explicitly
		// operator-reviewed lost run instead of holding the card forever.
		if r.Stage == "plan" && projection && claim.Projection != nil {
			return native, requirements.StageRecoveryEvidence{LostRun: &requirements.LostRunRecovery{}}, nil
		}
		return "", empty, heldInspectionError(err)
	}
	if runtimeAbort {
		return native, requirements.StageRecoveryEvidence{RuntimeAbort: &requirements.RuntimeAbortRecovery{UnresolvedCommands: n}}, nil
	}
	if p := claim.Projection; p != nil {
		receipt := requirements.ProjectionRecovery{
			NativeCommands: len(p.Commands), NativeCalls: p.Calls, MissingCommands: n, CompletedAt: p.CompletedAt, Digest: p.Digest,
		}
		if plan := p.Plan; plan != nil {
			discarded := &requirements.DiscardedPlan{ProjectionRecovery: receipt, SandboxDenials: plan.Denied, WebSearches: plan.Searches, Discoveries: plan.Discoveries}
			if n == 0 {
				discarded.DraftSHA256 = hex.EncodeToString(plan.Report[:])
			}
			for _, exit := range plan.Exits {
				if exit != 0 {
					discarded.NonzeroExits++
				}
			}
			return native, requirements.StageRecoveryEvidence{DiscardedPlan: discarded}, nil
		}
		if interactive := p.DoLedger; interactive != nil {
			if interactive.Terminal == "" {
				if r.Attempt == 1 && r.Generation == 1 && r.Unconfirmed != nil && receipt.CompletedAt > r.Unconfirmed.At {
					return native, requirements.StageRecoveryEvidence{DoCompletion: &requirements.DoCompletionRecovery{
						ProjectionRecovery: receipt, NonzeroExits: interactive.Nonzero,
					}}, nil
				}
				return native, requirements.StageRecoveryEvidence{MixedExit: &requirements.MixedExitRecovery{
					ProjectionRecovery: receipt, NonzeroExits: interactive.Nonzero,
				}}, nil
			}
			// The interactive prefix requires exactly one failed pre-tool hook
			// immediately before the terminal. Never report this as all-success.
			return native, requirements.StageRecoveryEvidence{Interactive: &requirements.InteractiveRecovery{
				ProjectionRecovery: receipt, TerminalWrites: interactive.Writes, NonzeroExits: interactive.Nonzero, FailedHooks: 1,
			}}, nil
		}
		return native, requirements.StageRecoveryEvidence{Projection: &receipt}, nil
	}
	return native, requirements.StageRecoveryEvidence{FailedCommands: n}, nil
}

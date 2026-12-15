package requirementruntime

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

// Read only after stageRecords has verified the claim, account, session and
// submission. A snapshot alone lacks the run and event IDs needed for a hold.
func stageTerminal(ctx context.Context, c *chatruntime.Service, s *chatruntime.Session, cmd *chatruntime.Command, snap *chatruntime.StageSnapshot) (chatruntime.StageReceipt, error) {
	turn, run := str(cmd.Result["turnId"]), str(cmd.Result["runId"])
	var empty chatruntime.StageReceipt
	if snap == nil || snap.SessionID != cmd.SessionID || s.SessionID != cmd.SessionID || turn == "" || run == "" || cmd.AcceptedSeq < 0 || cmd.AcceptedSeq > snap.ThroughSeq ||
		(s.ActiveTurn == nil) != (snap.ActiveTurn == nil) || snap.ActiveTurn != nil && (snap.ActiveTurn.TurnID != turn || snap.ActiveTurn.RunID != run || snap.ActiveTurn.NativeTurnID != s.ActiveTurn.NativeTurnID) {
		return empty, fmt.Errorf("%w: 原生快照与阶段轮次不匹配", requirements.ErrConflict)
	}
	if snap.ActiveTurn != nil {
		return empty, nil
	}
	ev, err := c.UnderlyingStore().Events.StageTerminal(ctx, s, cmd)
	if err != nil || ev.Seq > snap.ThroughSeq || ev.Seq <= cmd.AcceptedSeq || ev.Source.Provider != s.Provider {
		return empty, fmt.Errorf("%w: 缺少匹配本轮提交的原生终态", requirements.ErrConflict)
	}
	if failed := snap.FailedTurn; failed != nil && (failed.TurnID != turn || failed.OutcomeUnknown && !ev.StageOutcomeUnknown(s)) {
		return empty, fmt.Errorf("%w: 失败记录与本轮原生终态不匹配", requirements.ErrConflict)
	}
	return ev, nil
}

// Never put native errors, command text or tool output on the public board.
func unconfirmedStage(s *chatruntime.Session, ev chatruntime.EventEnvelope) (requirements.StageObservation, error) {
	o := requirements.StageObservation{
		SessionID: ev.SessionID, TurnID: ev.TurnID, State: requirements.StageOutcomeUnknown,
		Unconfirmed: &requirements.UnconfirmedOutcome{EventID: ev.EventID, RunID: ev.RunID, Seq: ev.Seq, Kind: ev.Type, At: ev.At},
		Reason:      "原生轮次已结束，工具执行结果待核对",
	}
	switch ev.Type {
	case "turn.failed":
		o.Reason = "管理端收到失败记录，原生执行结果待核对"
		failure, _ := ev.Payload["error"].(map[string]any)
		switch failure["code"] {
		case "stage_projection_busy":
			o.Reason = "管理端写入时间线时数据库忙，原生轮次可能仍在运行，请核对原会话，勿重试"
		case "stage_projection_timeout":
			o.Reason = "管理端写入时间线超时，原生轮次可能仍在运行，请核对原会话，勿重试"
		}
	case "run.lost":
		o.Reason = "原生轮次失联，执行结果待核对"
	}
	observed, _ := s.RuntimeBinding["requirementStageObserved"].(map[string]any)
	if observed["turnId"] == ev.TurnID {
		thread := str(observed["threadId"])
		if observed["accountRef"] != s.ExecutionAccountRef || thread == "" || thread != s.RuntimeBinding["nativeSessionId"] {
			return requirements.StageObservation{}, fmt.Errorf("%w: 原生阶段账号或线程不匹配", requirements.ErrConflict)
		}
		// A replacement thread can be bound before it actually starts a
		// native turn. Only record a separately anchored terminal identity.
		if s.RuntimeBinding["stageCanonicalTurnId"] == ev.TurnID && str(s.RuntimeBinding["stageNativeTurnId"]) != "" {
			o.Unconfirmed.NativeThreadID = thread
		}
	}
	return o, nil
}

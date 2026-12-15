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
	return readStageTerminal(ctx, c, s, cmd, snap, false)
}

func readStageTerminal(ctx context.Context, c *chatruntime.Service, s *chatruntime.Session, cmd *chatruntime.Command, snap *chatruntime.StageSnapshot, held bool) (chatruntime.StageReceipt, error) {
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
	if err != nil && held {
		// Storage failure is not contradictory evidence. Only return fixed
		// messages: raw store errors need not be safe for the board.
		if issue, ok := chatruntime.AsRuntimeError(err); !ok || issue.Code != "requirement_stage_turn_mismatch" {
			return empty, requirements.ErrStageEvidenceUnavailable
		}
	}
	if err != nil || ev.Seq > snap.ThroughSeq || ev.Seq <= cmd.AcceptedSeq || ev.Source.Provider != s.Provider {
		return empty, fmt.Errorf("%w: 缺少匹配本轮提交的原生终态", requirements.ErrConflict)
	}
	if failed := snap.FailedTurn; failed != nil && (failed.TurnID != turn || failed.OutcomeUnknown && !ev.StageOutcomeUnknown(s)) {
		return empty, fmt.Errorf("%w: 失败记录与本轮原生终态不匹配", requirements.ErrConflict)
	}
	return ev, nil
}

// Read only the matched terminal, never copy a raw error or its message.
func terminalFailureSummary(ev chatruntime.EventEnvelope, unconfirmed bool) string {
	failure, _ := ev.Payload["error"].(map[string]any)
	code, _ := failure["code"].(string)
	if unconfirmed && code == "codex_turn_failed" {
		// A native failure can coexist with an unresolved tool outcome.
		return "原生轮次报告失败，工具执行结果待核对，勿重试"
	}
	if code == "chat_turn_failed" && failure["message"] == "context deadline exceeded" {
		code = "stage_deadline_exceeded"
	}
	return requirements.StageFailureSummary(code)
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
		o.Reason = terminalFailureSummary(ev, true)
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

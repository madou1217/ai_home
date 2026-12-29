package chatruntime

import (
	"context"
	"database/sql"
)

// StageToolSummary counts uncertain completion records, not operations to
// retry. An open item and an uncertain terminal are separate evidence.
type StageToolSummary struct {
	Original        HistoricalStageSource `json:"-"`
	UnknownCount    int
	FirstUnknownSeq int64
	Pending         bool
	TerminalUnknown bool
}

// HistoricalStageSource belongs to the verified submission, not the latest
// session. Local paths and native IDs are never part of the management DTO.
type HistoricalStageSource struct {
	Home, Path, NativeTurn, Model, Effort string
	Terminal                              string
	EndedAt                               int64
	ShellIDs                              map[string]struct{} `json:"-"`
}

// HistoricalStageTools has no control semantics. The session may have since
// resumed. Check the original command window, including the last native
// binding inside that window, never the session's current native thread.
func (r *EventRepository) HistoricalStageTools(ctx context.Context, s *Session, cmd *Command, thread string, cursor int64) (StageToolSummary, error) {
	if s == nil || !stageOwnedSession(s) || cmd == nil || cmd.CommandID == "" || cmd.Type != "turn.submit" || cmd.Status != "completed" ||
		cmd.SessionID != s.SessionID || thread == "" || cmd.AcceptedSeq < 0 || cursor <= cmd.AcceptedSeq || cursor > s.LastEventSeq || cursor-cmd.AcceptedSeq > 32768 {
		return StageToolSummary{}, stageControlMismatch()
	}
	var receipt StageReceipt
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		all, loadErr := r.db.eventLog.readSession(s.SessionID, false)
		if loadErr != nil {
			return loadErr
		}
		var count int64
		var end *EventEnvelope
		var anchor *EventEnvelope
		for i := range all {
			ev := &all[i]
			if ev.Seq <= cmd.AcceptedSeq || ev.Seq > cursor {
				continue
			}
			count++
			if ev.Seq == cursor {
				end = ev
			} else if ev.Type == "session.runtime.bound" || ev.Type == "session.runtime.rebound" {
				anchor = ev
			}
		}
		if count != cursor-cmd.AcceptedSeq || end == nil || anchor == nil {
			return stageControlMismatch()
		}
		if end.Seq != cursor || end.TurnID == "" || end.TurnID != cmd.Result["turnId"] || end.RunID == "" || end.RunID != cmd.Result["runId"] || end.Source.Provider != s.Provider ||
			end.Type != "turn.failed" && end.Type != "turn.interrupted" && end.Type != "turn.completed" && end.Type != "run.lost" {
			return stageControlMismatch()
		}
		binding, _ := anchor.Payload["runtimeBinding"].(map[string]any)
		obs, _ := binding["requirementStageObserved"].(map[string]any)
		if anchor.Source.Provider != s.Provider || anchor.TurnID != "" && anchor.TurnID != end.TurnID || anchor.RunID != "" && anchor.RunID != end.RunID ||
			binding["nativeSessionId"] != thread || binding["stageCanonicalTurnId"] != end.TurnID || asString(binding["stageNativeTurnId"]) == "" ||
			obs["turnId"] != end.TurnID || obs["threadId"] != thread || obs["accountRef"] != s.ExecutionAccountRef {
			return stageControlMismatch()
		}
		receipt.tools.Original = HistoricalStageSource{
			Home: asString(obs["codexHome"]), Path: asString(obs["rolloutPath"]),
			NativeTurn: asString(binding["stageNativeTurnId"]),
			Model:      asString(obs["model"]), Effort: asString(obs["reasoningEffort"]),
			Terminal: end.Type, EndedAt: end.At,
		}
		receipt.EventEnvelope = *end
		// The verified anchor above is local to this historical submission.
		receipt.tools.TerminalUnknown = terminalOutcomeUnknown(end.Type, end.Payload, s.Provider == "codex")
		// Context overflow can replace the native thread without changing
		// the canonical turn/run. Never compare a whole run to a suffix.
		if receipt.tools.TerminalUnknown && end.Type == "turn.failed" && singleStageAnchor(all, cmd, *end) {
			receipt.tools.Original.ShellIDs = make(map[string]struct{})
		}
		return receipt.readItems(r.db.eventLog, cmd)
	})
	if err != nil {
		return StageToolSummary{}, err
	}
	return receipt.tools, nil
}

// Fail closed just for the optional native comparison. Initial binding
// updates before turn/start have no canonical turn anchor for this submit.
func singleStageAnchor(all []EventEnvelope, cmd *Command, end EventEnvelope) bool {
	count := 0
	for _, ev := range all {
		if ev.Seq <= cmd.AcceptedSeq || ev.Seq >= end.Seq {
			continue
		}
		if ev.Type != "session.runtime.bound" && ev.Type != "session.runtime.rebound" {
			continue
		}
		binding, _ := ev.Payload["runtimeBinding"].(map[string]any)
		if binding["stageCanonicalTurnId"] == end.TurnID {
			count++
		}
	}
	return count == 1
}

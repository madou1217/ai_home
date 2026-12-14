package requirementruntime

import (
	"context"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

type turnFacts struct {
	final         string
	hadWork       bool
	seenAssistant bool
}

type terminalReplay struct {
	steps []requirements.ProgressUpdate
	facts turnFacts
}

func liveTurnFacts(chat ChatSessionPort, sessionID, turnID string) (turnFacts, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	snapshot, err := chat.GetSnapshot(ctx, sessionID)
	if err != nil {
		return turnFacts{}, err
	}
	return recordedTurnFacts(ctx, chat, snapshot, turnID)
}

// Traverse the matching turn's stored timeline newest first. Large turns may
// place all tool activity before the initial page of assistant messages.
func recordedTurnFacts(ctx context.Context, inspector SessionInspector, state *chatruntime.Snapshot, turnID string) (turnFacts, error) {
	var facts turnFacts
	if state == nil || turnID == "" {
		return facts, fmt.Errorf("缺少原生轮次快照")
	}
	page, before := state.Timeline, state.TimelineNextBefore
	reader, canPage := inspector.(interface {
		ReadTimeline(context.Context, string, string, int) (*chatruntime.TimelinePage, error)
	})
	seenTurn := false
	for {
		for index := len(page) - 1; index >= 0; index-- {
			item := page[index]
			if item.TurnID != turnID {
				if seenTurn && item.TurnID != "" {
					return facts, nil
				}
				continue
			}
			seenTurn = true
			facts.readItem(item, false, false)
			if facts.seenAssistant && facts.hadWork {
				return facts, nil
			}
		}
		if !canPage || before == nil || *before == "" {
			return facts, nil
		}
		older, err := reader.ReadTimeline(ctx, state.SessionID, *before, 100)
		if err != nil {
			return facts, err
		}
		if older == nil || len(older.Items) == 0 {
			return facts, nil
		}
		page, before = older.Items, older.NextBefore
		if !older.HasMore {
			before = nil
		}
	}
}

// Read items newest first. A terminal stage receipt is already limited to
// this submission, so it never needs the session-wide history fallback.
func stageTurnFacts(items []chatruntime.TimelineItem, stageReport bool) turnFacts {
	var facts turnFacts
	for i := len(items) - 1; i >= 0; i-- {
		facts.readItem(items[i], true, stageReport)
		if facts.seenAssistant && facts.hadWork {
			break
		}
	}
	return facts
}

func (facts *turnFacts) readItem(item chatruntime.TimelineItem, stage, allowPlan bool) {
	switch item.Kind {
	case "message", "plan":
		if facts.seenAssistant || item.Kind == "message" && str(item.Detail["role"]) != "assistant" {
			return
		}
		if !stage && (item.Kind != "message" || item.Status != "completed") {
			return
		}
		// In a managed stage, an unfinished or unpaired last answer must
		// never fall through to an older verdict or loop marker. Commentary
		// can still report AIH_STEP progress, not authorize a transition.
		facts.seenAssistant = true
		if item.Status != "completed" || item.Content == nil || stage && str(item.Detail["phase"]) == "commentary" {
			return
		}
		if item.Kind == "message" || allowPlan && str(item.Detail["state"]) == "proposed" {
			facts.final = *item.Content
		}
	case "shell", "command", "terminal", "tool", "file_change":
		if kind, _ := toolResult(item.Status); kind != "tool.outcome_unknown" {
			facts.hadWork = true
		}
	}
}

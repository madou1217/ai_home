package requirementruntime

import (
	"context"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

type turnFacts struct {
	final   string
	hadWork bool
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
	return readTurnFacts(ctx, inspector, state, turnID, false)
}

func readTurnFacts(ctx context.Context, inspector SessionInspector, state *chatruntime.Snapshot, turnID string, stageReport bool) (turnFacts, error) {
	var facts turnFacts
	if state == nil || turnID == "" {
		return facts, fmt.Errorf("缺少原生轮次快照")
	}
	page, before := state.Timeline, state.TimelineNextBefore
	reader, canPage := inspector.(interface {
		ReadTimeline(context.Context, string, string, int) (*chatruntime.TimelinePage, error)
	})
	seenTurn, seenAssistant := false, false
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
			switch item.Kind {
			case "message", "plan":
				final := item.Kind == "message" && str(item.Detail["role"]) == "assistant"
				if stageReport {
					// turn/plan/updated uses a synthetic codex-plan:<turn> item.
					// Only item/completed for a native proposed plan is a report.
					final = final && str(item.Detail["phase"]) != "commentary" || item.Kind == "plan" && str(item.Detail["state"]) == "proposed" && item.ID != "codex-plan:"+item.TurnID
				}
				if !seenAssistant && item.Status == "completed" && final {
					seenAssistant = true
					if item.Content != nil {
						facts.final = *item.Content
					}
				}
			case "shell", "command", "terminal", "tool", "file_change":
				switch item.Status {
				case "completed", "failed", "cancelled", "canceled":
					facts.hadWork = true
				}
			}
			if seenAssistant && facts.hadWork {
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

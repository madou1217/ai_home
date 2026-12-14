package requirements

import (
	"fmt"
	"strings"
)

func stepBlockage(steps []Step) string {
	count, first, reason := 0, 0, ""
	for i, step := range steps {
		if step.Status != "blocked" {
			continue
		}
		count++
		if count == 1 {
			first = i + 1
		}
		if reason == "" && strings.TrimSpace(step.BlockedReason) != "" {
			first, reason = i+1, strings.TrimSpace(step.BlockedReason)
		}
	}
	if count == 0 {
		return ""
	}
	if reason == "" {
		reason = "未记录具体原因，请核对步骤和执行记录"
	}
	return fmt.Sprintf("暂停时仍有 %d 个步骤受阻 · 步骤 %d：%s", count, first, truncateRunes(BlockerSummary(reason), 120))
}

// A view only. Never write a derived reason into a stored stage receipt.
type StageRunView struct {
	StageRun
	StepBlockage string `json:"stepBlockage,omitempty"`
}

func (item *Requirement) pausedSteps(r *StageRun) []Step {
	if item.Mode != ModeLoop || r.Stage != "do" || r.Status != "paused" || r.BlockedReason == "" ||
		r.ControlIntent != "" || r.DeferredLoopID != "" || r.Unconfirmed != nil || r.ID == "" || r.TurnID == "" || r.SessionID == "" {
		return nil
	}
	if r.Revision == item.ExecutionRevision {
		if item.Status == StatusPaused && item.ActiveStageRunID == r.ID && item.SessionID == r.SessionID && item.TurnID == r.TurnID {
			return item.Steps
		}
		return nil
	}
	// Only the run that actually replanned this revision owns its final step
	// snapshot. Earlier attempts in the same revision may have different facts.
	if r.Revision < item.ExecutionRevision {
		for _, receipt := range r.ControlReceipts {
			if receipt.Action != "replan" || receipt.ResultRunID != r.ID || receipt.RequestID == "" {
				continue
			}
			for _, c := range item.Interventions {
				if c.Type == "rework" && c.FromRevision == r.Revision && c.ToRevision == r.Revision+1 && strings.TrimSpace(c.RequestID) == receipt.RequestID {
					return c.PreviousSteps
				}
			}
		}
	}
	return nil
}

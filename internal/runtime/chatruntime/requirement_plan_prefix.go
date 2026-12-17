package chatruntime

import (
	"crypto/sha256"

	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

// A fresh stage initially publishes the observed thread before attaching
// nativeSessionId. Pin each partial binding to the final dispatch. Neither
// a replacement thread nor a second anchor may enter this path.
type planPrefix struct {
	projectionLifecycle
	draft   *failedDraft
	ordered []string
}

type projectionLifecycle struct {
	initialPolicy, bound, settling, finalPolicy bool
	previousRun                                 string
	messages                                    map[string]string
	settled                                     map[string]bool
}

func (p *projectionLifecycle) binding(b map[string]any, s *Session, target stageControlTarget) bool {
	if !CanonicalJSONEquals(b["requirementStage"], requirementStage(s)) || b["runtimeId"] != "codex:"+s.ExecutionAccountRef {
		return false
	}
	if thread, ok := b["nativeSessionId"]; ok {
		if thread != target.thread {
			return false
		}
		p.bound = true
		return true
	}
	return !p.bound && b["stageCanonicalTurnId"] == "" && b["stageNativeTurnId"] == ""
}

func (p *projectionLifecycle) policy(ev EventEnvelope, s *Session, queued bool, target stageControlTarget, mode string) bool {
	v, _ := ev.Payload["policy"].(map[string]any)
	if v["approvalMode"] != mode || !CanonicalJSONEquals(v["requirementStage"], requirementStage(s)) {
		return false
	}
	if !queued {
		if p.initialPolicy {
			return false
		}
		initial := CloneMap(s.Policy)
		if p.previousRun == "" {
			delete(initial, "queueControl")
		} else {
			initial["queueControl"] = map[string]any{"paused": false, "reason": "completed", "lastRunId": p.previousRun}
		}
		p.initialPolicy = CanonicalJSONEquals(v, initial)
		return p.initialPolicy
	}
	ctrl, _ := v["queueControl"].(map[string]any)
	if p.finalPolicy || !p.settling || ctrl["reason"] != "tool_outcome_unknown" || ctrl["lastRunId"] != target.run || !CanonicalJSONEquals(v, s.Policy) {
		return false
	}
	p.finalPolicy = true
	return true
}

// Derived settlements close the UI, not the native process. Only allow
// them at the end, tied to a real start. In particular, two concurrently
// started shells may have finished in the opposite order on the provider.
func (p *planPrefix) item(ev EventEnvelope, proof *codexrollout.ClosedProjection, records map[string]stageToolRecord) bool {
	item, _ := ev.Payload["item"].(map[string]any)
	detail, _ := item["detail"].(map[string]any)
	id := ev.ItemID
	if id == "" || item["id"] != id || item["turnId"] != ev.TurnID || p.settled[id] {
		return false
	}
	settled := ev.Payload["stageSettlement"] == true
	if settled {
		if ev.Type != "timeline.item.completed" || p.finalPolicy || p.settled[id] {
			return false
		}
		// A derived settlement may repeat an item already closed in the
		// persisted prefix (for example a commentary message); it adds no
		// new work and must not advance the native item order again.
		if p.messages[id] == "completed" {
			p.settling = true
			p.settled[id] = true
			p.messages[id] = "settled"
			return true
		}
		p.settling = true
		p.settled[id] = true
	}
	if p.ordered != nil && ev.Type == "timeline.item.completed" {
		if len(p.ordered) == 0 || p.ordered[0] != id {
			return false
		}
		p.ordered = p.ordered[1:]
	}
	if p.draft != nil && id == p.draft.id {
		return p.draft.item(ev, item, detail, settled)
	}
	if !projectionKind(proof.Items[id], item["kind"]) {
		return false
	}
	if item["kind"] != "shell" {
		_, assistantCommentary := proof.Plan.Comments[id]
		assistantCommentary = assistantCommentary && item["kind"] == "message"
		if item["kind"] != "reasoning" && (item["kind"] != "message" || detail["role"] != "user") && !assistantCommentary {
			return false
		}
		if settled {
			if item["kind"] != "reasoning" || item["status"] != "failed" {
				return false
			}
			// A structured Plan can lose the timeline while a reasoning
			// item is open. Its terminal settlement is not a tool receipt;
			// an empty detail only describes that still-open reasoning item.
			if p.ordered != nil && p.messages[id] == "running" {
				if detail["metrics"] == nil && len(detail) != 0 {
					return false
				}
				p.messages[id] = "settled"
				return true
			}
			if detail["metrics"] == nil {
				return false
			}
			return p.messages[id] == "completed"
		}
		if ev.Type == "timeline.item.started" {
			if p.messages[id] != "" || item["status"] != "running" {
				return false
			}
			p.messages[id] = "running"
		} else {
			if p.messages[id] != "running" || item["status"] != "completed" {
				return false
			}
			p.messages[id] = "completed"
		}
		return true
	}
	shell := stageShellFields(detail)
	if shell.cwd != proof.Cwd || !proof.MatchesCommand(id, shell.process, shell.command) || !collectStageTool(ev, records) {
		return false
	}
	if settled {
		return item["status"] == "unknown" && detail["exitCode"] == nil
	}
	if ev.Type == "timeline.item.started" {
		return detail["exitCode"] == nil
	}
	exit, ok := asSafeInt64(detail["exitCode"])
	want, known := proof.Plan.Exits[id]
	if !ok || !known || exit != want {
		return false
	}
	return exit == 0 && item["status"] == "completed" || p.ordered != nil && exit > 0 && item["status"] == "failed"
}

func (p *projectionLifecycle) permits(ev EventEnvelope) bool {
	if p.finalPolicy {
		return ev.Type == "turn.failed"
	}
	if flag, ok := ev.Payload["stageSettlement"]; ok {
		return flag == true && ev.Type == "timeline.item.completed"
	}
	return !p.settling || ev.Type == "session.policy.changed"
}

func (p *planPrefix) delta(ev EventEnvelope, rec stageToolRecord) bool {
	detail, _ := ev.Payload["detail"].(map[string]any)
	if p.draft != nil && ev.ItemID == p.draft.id {
		return p.draft.delta(ev, detail)
	}
	if rec.kind == "shell" {
		return rec.status == "" && detail["channel"] == "output"
	}
	if p.messages[ev.ItemID] != "running" {
		return false
	}
	return detail["channel"] == "summary" || len(detail) == 0 && ev.Type == "timeline.item.delta"
}

func planRPCItem(closure *codexrollout.PlanClosure, item map[string]any, kind string) bool {
	if item["status"] != nil {
		return false
	}
	if kind == "WebSearch" {
		id, _ := item["id"].(string)
		return closure.MatchesSearch(id, item)
	}
	if kind == "AgentMessage" {
		text, _ := item["text"].(string)
		phase, _ := item["phase"].(string)
		if phase == "commentary" {
			digest, known := closure.Comments[asString(item["id"])]
			return text != "" && known && sha256.Sum256([]byte(text)) == digest
		}
		return closure.Structured && (phase == "" || phase == "final_answer") && text != "" && sha256.Sum256([]byte(text)) == closure.Report
	}
	if kind == "Plan" {
		text, _ := item["text"].(string)
		return text != "" && sha256.Sum256([]byte(text)) == closure.Report
	}
	return true
}

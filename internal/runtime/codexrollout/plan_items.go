package codexrollout

import (
	"crypto/sha256"
	"encoding/json"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

func planMode(p map[string]any, model, effort string) bool {
	mode, _ := p["collaboration_mode"].(map[string]any)
	settings, _ := mode["settings"].(map[string]any)
	return mode["mode"] == "plan" && settings["model"] == model && settings["reasoning_effort"] == effort
}

// A structured-output Plan may arrive as a single final assistant item.
// Keep no assistant text; the response, terminal and independent RPC item
// must all attest to exactly the same structured report.
func structuredPlan(item map[string]any) ([sha256.Size]byte, bool) {
	content, _ := item["content"].([]any)
	// Cross-protocol providers return plain assistant messages without Codex
	// phase metadata. Treat an absent phase as a final answer when the strict
	// structured plan shape and digest checks below still match. Explicit
	// non-final phases remain rejected.
	if phase, _ := item["phase"].(string); phase != "" && phase != "final_answer" || len(content) != 1 {
		return [sha256.Size]byte{}, false
	}
	part, _ := content[0].(map[string]any)
	raw, _ := part["text"].(string)
	object, err := jsondocument.Object([]byte(raw))
	text, _ := object["summary"].(string)
	body, start := strings.CutPrefix(text, "<proposed_plan>\n")
	body, end := strings.CutSuffix(body, "\n</proposed_plan>")
	// Some cross-protocol models return the structured summary payload without
	// the optional <proposed_plan> wrapper. Keep the strict single-key JSON,
	// content-part and non-empty digest checks; only the wrapper is optional.
	wrappedOK := start && end && strings.TrimSpace(body) != "" && !strings.Contains(body, "<proposed_plan>") && !strings.Contains(body, "</proposed_plan>")
	plainOK := !start && !end && strings.TrimSpace(text) != "" && !strings.Contains(text, "<proposed_plan>") && !strings.Contains(text, "</proposed_plan>")
	return sha256.Sum256([]byte(raw)), err == nil && len(object) == 1 && part["type"] == "Text" && len(part) == 2 &&
		(wrappedOK || plainOK)
}

// The rollout emits the Plan item and then its framed assistant message.
// No other answer, input attachment or late user instruction is admissible.
func (l *planLedger) message(p map[string]any, plan *PlanClosure) bool {
	content, _ := p["content"].([]any)
	if len(content) == 0 || l.delivered {
		return false
	}
	switch p["role"] {
	case "developer", "user":
		if l.report || p["role"] == "user" && l.user {
			return false
		}
		for _, raw := range content {
			entry, _ := raw.(map[string]any)
			if _, ok := entry["text"].(string); !ok || entry["type"] != "input_text" {
				return false
			}
		}
		return true
	case "assistant":
		entry, _ := content[0].(map[string]any)
		raw, _ := entry["text"].(string)
		id, _ := p["id"].(string)
		phase, _ := p["phase"].(string)
		if phase == "commentary" && !l.report {
			if l.commentaryFrames == nil {
				l.commentaryFrames = map[string]bool{}
			}
			hash := sha256.Sum256([]byte(raw))
			if len(content) != 1 || entry["type"] != "output_text" || raw == "" || p["status"] != "completed" || id == "" ||
				l.commentaryFrames[id] || plan.Comments[id] != hash {
				return false
			}
			l.commentaryFrames[id] = true
			return true
		}
		if plan.Structured {
			l.delivered = l.report && len(content) == 1 && entry["type"] == "output_text" && (phase == "" || phase == "final_answer") &&
				p["status"] == "completed" && p["id"] == plan.ItemOrder[len(plan.ItemOrder)-1] && sha256.Sum256([]byte(raw)) == plan.Report
			return l.delivered
		}
		text, start := strings.CutPrefix(raw, "<proposed_plan>\n")
		text, end := strings.CutSuffix(text, "</proposed_plan>")
		l.delivered = l.report && len(content) == 1 && entry["type"] == "output_text" && start && end && sha256.Sum256([]byte(text)) == plan.Report
		return l.delivered
	}
	return false
}

// Only retain a digest. Native RPC uses camel case for find_in_page.
func searchDigest(item map[string]any) ([sha256.Size]byte, bool) {
	var empty [sha256.Size]byte
	query, ok := item["query"].(string)
	action, _ := item["action"].(map[string]any)
	if !ok || query == "" {
		return empty, false
	}
	switch action["type"] {
	case "search":
		q, _ := action["query"].(string)
		queries, _ := action["queries"].([]any)
		if q == "" || len(queries) == 0 || len(action) != 3 {
			return empty, false
		}
		for _, raw := range queries {
			if text, ok := raw.(string); !ok || text == "" {
				return empty, false
			}
		}
	case "findInPage", "find_in_page":
		url, _ := action["url"].(string)
		pattern, _ := action["pattern"].(string)
		if url == "" || pattern == "" || len(action) != 3 {
			return empty, false
		}
		action = map[string]any{"type": "find_in_page", "url": url, "pattern": pattern}
	default:
		return empty, false
	}
	data, err := json.Marshal([]any{query, action})
	return sha256.Sum256(data), err == nil
}

func (p *PlanClosure) MatchesSearch(id string, item map[string]any) bool {
	digest, ok := searchDigest(item)
	want, seen := p.searchDigests[id]
	return ok && seen && digest == want
}

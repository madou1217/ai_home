package codexrollout

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
)

func planMode(p map[string]any, model, effort string) bool {
	mode, _ := p["collaboration_mode"].(map[string]any)
	settings, _ := mode["settings"].(map[string]any)
	return mode["mode"] == "plan" && settings["model"] == model && settings["reasoning_effort"] == effort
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

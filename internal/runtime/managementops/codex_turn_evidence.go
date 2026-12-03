package managementops

import "github.com/madou1217/ai_home/core/usageledger"

// A task start and matching turn_context establish a sequential transcript
// boundary, not a timestamp heuristic. A mismatched or overlapping boundary
// clears the evidence until a new explicit start.
type codexTurnEvidence struct {
	id        string
	confirmed bool
}

func (s *codexTurnEvidence) observe(entryType string, payload map[string]any) {
	id := strVal(payload, "turn_id")
	switch entryType {
	case "event_msg":
		switch strVal(payload, "type") {
		case "task_started":
			old := s.id
			*s = codexTurnEvidence{}
			if old != "" || !usageledger.ValidNativeSession("codex", id) {
				return
			}
			if root := strVal(payload, "root_turn_id"); root != "" && root != id {
				return
			}
			s.id = id
		case "task_complete", "turn_aborted", "task_aborted":
			*s = codexTurnEvidence{}
		}
	case "turn_context":
		root := strVal(payload, "root_turn_id")
		if s.id == "" || s.id != id || (root != "" && root != id) {
			*s = codexTurnEvidence{}
			return
		}
		s.confirmed = true
	}
}
func (s codexTurnEvidence) usageTurn(last map[string]any, d codexUsageDelta) string {
	if !s.confirmed || !usageledger.ValidNativeSession("codex", s.id) {
		return ""
	}
	snap, ok := normalizeCodexTokenUsage(last)
	if !ok || snap.InputTokens != d.InputTokens || snap.OutputTokens != d.OutputTokens || snap.CachedTokens != d.CacheReadInputTokens || snap.ReasoningTokens != d.ReasoningOutputTokens || snap.TotalTokens != d.TotalTokens {
		return ""
	}
	return s.id
}

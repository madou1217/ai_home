package managementops

import (
	"regexp"

	"github.com/madou1217/ai_home/core/usageledger"
)

var claudeMessageIDPattern = regexp.MustCompile(`^msg_[A-Za-z0-9_-]{1,240}$`)

// Only a contiguous, explicitly linked main transcript chain is evidence.
// Branches, unknown parents and missing identities remain unassigned.
type claudePromptEvidence struct{ session, uuid, prompt string }
type claudeMessageEvidence struct{ eventKey, session, prompt string }

func (s *claudePromptEvidence) observe(entry map[string]any) string {
	uuid := strVal(entry, "uuid")
	if uuid == "" {
		return ""
	}
	old := *s
	*s = claudePromptEvidence{}
	session := strVal(entry, "sessionId")
	sidechain, ok := entry["isSidechain"].(bool)
	if !ok || sidechain || !usageledger.ValidNativeSession("claude", session) || !usageledger.ValidNativeSession("claude", uuid) {
		return ""
	}
	typ := strVal(entry, "type")
	if typ == "user" && isClaudeRealUserPrompt(mapVal(entry, "message")) {
		p := strVal(entry, "promptId")
		if !usageledger.ValidNativeSession("claude", p) || strVal(entry, "turnPromptId") != p {
			return ""
		}
		*s = claudePromptEvidence{session, uuid, p}
		return p
	}
	if old.session != session || old.uuid == uuid || old.uuid != strVal(entry, "parentUuid") || !usageledger.ValidNativeSession("claude", old.prompt) {
		return ""
	}
	switch typ {
	case "assistant", "attachment", "system", "user":
		*s = claudePromptEvidence{session, uuid, old.prompt}
		return old.prompt
	default:
		return ""
	}
}

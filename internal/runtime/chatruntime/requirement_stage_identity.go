package chatruntime

import (
	"net/http"
	"strings"
)

// A malformed or partially lost stage binding must not become a rebindable Work
// session. Only persisted markers count; a resolver's policy is not authority.
func stageOwnedSession(sess *Session) bool {
	_, frozen := sess.RuntimeBinding["requirementStage"]
	_, marked := sess.Policy["requirementStage"]
	return frozen || marked
}

// Require the original target even for observers. Each review has its own
// checkout, and a continuation can legitimately keep the original session ID.
func checkStageTarget(sess *Session, in CreateSessionInput) error {
	if !stageOwnedSession(sess) {
		return nil
	}
	stage := requirementStage(sess)
	account, _ := stage["accountRef"].(string)
	requirementID, _ := stage["requirementId"].(string)
	phase, _ := stage["stage"].(string)
	nativeID, _ := sess.RuntimeBinding["nativeSessionId"].(string)
	policy, marked := sess.Policy["requirementStage"]
	if strings.TrimSpace(requirementID) == "" || (phase != "plan" && phase != "do" && phase != "review") ||
		(marked && !CanonicalJSONEquals(stage, policy)) ||
		sess.Provider != "codex" || in.Provider != sess.Provider ||
		strings.TrimSpace(account) == "" || account != sess.ExecutionAccountRef || in.ExecutionAccountRef != account ||
		IsChatSession(sess) || strings.TrimSpace(in.ProjectPath) != sess.ProjectPath ||
		(in.SessionID != "" && strings.TrimSpace(in.SessionID) != sess.SessionID) ||
		(in.NativeSessionID != "" && strings.TrimSpace(in.NativeSessionID) != nativeID) {
		return NewError("chat_session_identity_mismatch", http.StatusConflict, nil)
	}
	return nil
}

// Runtime refreshes may replay the frozen policy, but must not remove, create
// or change it. Observations and native thread replacement use separate keys.
func checkStagePatch(current, patch map[string]any) error {
	if next, present := patch["requirementStage"]; present {
		if original, ok := current["requirementStage"]; !ok || !CanonicalJSONEquals(original, next) {
			return NewError("chat_session_identity_mismatch", http.StatusConflict, nil)
		}
	}
	return nil
}

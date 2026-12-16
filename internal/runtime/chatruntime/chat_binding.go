package chatruntime

import (
	"net/http"
	"strings"
)

// A client may assert the account it observed, never select one via a command.
// Keep this precondition outside the persisted command and provider payloads.
func matchesChatBinding(sess *Session, expected any) bool {
	ref, ok := expected.(string)
	if !ok || !IsChatSession(sess) || strings.TrimSpace(ref) == "" {
		return false
	}
	return ref == sess.ExecutionAccountRef || (IsGatewayRuntimeScope(ref) && IsGatewayRuntimeScope(sess.ExecutionAccountRef))
}

func chatAccountMismatch() error {
	return NewErrorWithMessage("chat_session_account_mismatch", http.StatusConflict,
		"会话绑定的账号已变化，请从列表重新打开并核对账号。", nil)
}

// Pin the binding from the authoritative read through mailbox admission. Commands
// may overlap (notably interrupt); an explicit switch must run alone, including
// both the database write and actor replacement. Never wait behind a slow launch.
func (c *ChatSessionCoordinator) enterBinding(sessionID string, switching bool) (func(), error) {
	id := strings.TrimSpace(sessionID)
	c.mu.Lock()
	defer c.mu.Unlock()
	count := c.bindings[id]
	if count < 0 || (switching && count > 0) {
		return nil, NewError("chat_execution_credential_change_conflict", http.StatusConflict, nil)
	}
	if switching {
		c.bindings[id] = -1
	} else {
		c.bindings[id] = count + 1
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.bindings[id] > 1 {
			c.bindings[id]--
		} else {
			delete(c.bindings, id)
		}
	}, nil
}

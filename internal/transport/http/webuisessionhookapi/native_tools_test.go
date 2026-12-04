package webuisessionhookapi

import "testing"

func TestNativeToolActualClaudeFailureShape(t *testing.T) {
	body := map[string]any{"nativeRunId": "ar_0123456789abcdef0123456789abcdef"}
	raw := map[string]any{
		"tool_use_id": "toolu_fixture_1", "tool_name": "Read",
		"prompt_id": "22345678-1234-4234-8234-123456789abc",
		"error":     "fixture file does not exist", "tool_input": map[string]any{"file_path": "/private/fixture/missing.txt"},
	}
	session := "12345678-1234-4234-8234-123456789abc"
	account := "acct_0123456789abcdef0123"
	event, ok := nativeToolEvent(body, raw, "claude", session, "PostToolUseFailure", account)
	if !ok || event.Phase() != 4 || event.CallID != "toolu_fixture_1" || event.TaskID != raw["prompt_id"] || event.Name != "Read" {
		t.Fatalf("actual failure rejected: %+v %v", event, ok)
	}
	// A result body or an exit status must not manufacture a failure hook.
	if event, ok = nativeToolEvent(body, raw, "claude", session, "PostToolUse", account); !ok || event.Phase() != 2 {
		t.Fatalf("return misclassified: %+v %v", event, ok)
	}
	raw["toolUseId"] = "different"
	if _, ok = nativeToolEvent(body, raw, "claude", session, "PostToolUseFailure", account); ok {
		t.Fatal("conflicting aliases accepted")
	}
	delete(raw, "toolUseId")
	delete(raw, "prompt_id")
	if _, ok = nativeToolEvent(body, raw, "claude", session, "PostToolUseFailure", account); ok {
		t.Fatal("missing task accepted")
	}
}

func TestNativeToolActualCodexNonzeroExitShape(t *testing.T) {
	body := map[string]any{"nativeRunId": "ar_0123456789abcdef0123456789abcdef"}
	raw := map[string]any{
		"tool_use_id": "call_fixture_tool_1", "tool_name": "Bash",
		"turn_id":       "22345678-1234-4234-8234-123456789abc",
		"tool_response": "Process exited with code 7",
	}
	session := "12345678-1234-4234-8234-123456789abc"
	account := "acct_0123456789abcdef0123"
	event, ok := nativeToolEvent(body, raw, "codex", session, "PostToolUse", account)
	if !ok || event.Phase() != 2 || event.TaskID != raw["turn_id"] || event.CallID != raw["tool_use_id"] {
		t.Fatalf("Codex nonzero exit is a returned hook, not an explicit failure event: %+v %v", event, ok)
	}
}

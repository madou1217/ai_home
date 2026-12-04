package webuisessionhookapi

import "github.com/madou1217/ai_home/core/usageledger"

// Accept only the explicit native identity fields and reject conflicting
// aliases. Never infer a tool identity from name, input, time or invocationNum.
func nativeToolEvent(body, raw map[string]any, provider, session, event, account string) (usageledger.NativeToolEvent, bool) {
	if event != "PreToolUse" && event != "PostToolUse" && event != "PostToolUseFailure" {
		return usageledger.NativeToolEvent{}, false
	}
	if provider != "codex" && provider != "claude" {
		return usageledger.NativeToolEvent{}, false
	}
	field := func(a, b string) (string, bool) {
		x, xPresent := raw[a]
		y, yPresent := raw[b]
		xs, xOK := x.(string)
		ys, yOK := y.(string)
		if xPresent && !xOK || yPresent && !yOK || xPresent && yPresent && xs != ys {
			return "", false
		}
		if xPresent {
			return xs, true
		}
		return ys, yPresent
	}
	call, ok := field("tool_use_id", "toolUseId")
	if !ok {
		return usageledger.NativeToolEvent{}, false
	}
	name, ok := field("tool_name", "toolName")
	if !ok {
		return usageledger.NativeToolEvent{}, false
	}
	var task string
	if provider == "claude" {
		task, ok = field("prompt_id", "promptId")
	} else {
		task, ok = field("turn_id", "turnId")
	}
	if !ok {
		return usageledger.NativeToolEvent{}, false
	}
	e := usageledger.NativeToolEvent{RunID: anyText(body["nativeRunId"]), Provider: provider, AccountRef: account, SessionID: session, TaskID: task, CallID: call, Name: name, Event: event}
	return e, e.Phase() != 0
}

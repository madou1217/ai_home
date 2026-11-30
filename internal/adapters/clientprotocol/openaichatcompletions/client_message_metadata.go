package openaichatcompletions

import "encoding/json"

// validateClientMessageMetadata accepts only the specific attribution fields
// emitted by the CodeBuddy family. None of these untrusted message-local
// identifiers affect the Canonical model, account, tool identity or content.
func validateClientMessageMetadata(message messageDTO, field string) error {
	role := message.Role
	entries := []struct {
		name    string
		value   *string
		allowed bool
	}{
		{"agent", message.Agent, role == "user" || role == "assistant" || role == "tool"},
		{"conversationRequestId", message.ConversationRequestID, role == "user" || role == "assistant" || role == "tool"},
		{"messageId", message.MessageID, role == "assistant" || role == "tool"},
		{"model", message.ClientModel, role == "assistant" || role == "tool"},
		{"requestModelId", message.RequestModelID, role == "assistant" || role == "tool"},
		{"requestModelName", message.RequestModelName, role == "assistant" || role == "tool"},
		{"traceId", message.TraceID, role == "assistant" || role == "tool"},
	}
	for _, entry := range entries {
		if entry.value != nil && (!entry.allowed || len(*entry.value) > 256) {
			return invalidField(field + "." + entry.name)
		}
	}
	if message.StepSeq != nil && (role != "assistant" && role != "tool" || *message.StepSeq < 0) {
		return invalidField(field + ".stepSeq")
	}
	// Accept only the known, bounded accounting metadata of assistant messages.
	// Do not interpret client-reported usage or project it into Canonical.
	for _, entry := range []struct {
		name  string
		value json.RawMessage
	}{
		{"usage", message.ClientUsage}, {"rawUsage", message.ClientRawUsage},
	} {
		if !hasJSONValue(entry.value) {
			continue
		}
		var object map[string]json.RawMessage
		if role != "assistant" || len(entry.value) > 16*1024 || json.Unmarshal(entry.value, &object) != nil || object == nil {
			return invalidField(field + "." + entry.name)
		}
	}
	return nil
}

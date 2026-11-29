package inference

// RestoreAssistantThinking replaces one leading visible summary with the
// original signed thinking block. It preserves all other request fields,
// message positions, tool IDs, arguments, and validated tool pairing.
func (request Request) RestoreAssistantThinking(index int, thinking ReasoningContent) (Request, error) {
	if index < 0 || index >= len(request.messages) || thinking.ReasoningKind() != ReasoningThinking || !thinking.IsValid() {
		return request, ErrInvalidReasoning
	}
	m := request.messages[index]
	if m.Role() != RoleAssistant || len(m.contents) == 0 {
		return request, ErrInvalidReasoning
	}
	old, ok := m.contents[0].(ReasoningContent)
	if !ok || old.ReasoningKind() != ReasoningSummary || old.Text() != thinking.Text() {
		return request, ErrInvalidReasoning
	}
	contents := m.Contents()
	contents[0] = thinking
	rebuilt, err := newMessage(m.Role(), m.Phase(), contents)
	if err != nil {
		return request, err
	}
	next := request
	next.messages = append([]Message(nil), request.messages...)
	next.messages[index] = rebuilt
	next.capabilities = deriveRequiredCapabilities(next)
	return next, nil
}

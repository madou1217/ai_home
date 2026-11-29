package inference

import "strings"

// RestoreAssistantThinking restores the original leading provider reasoning
// blocks after the caller has authenticated the entire visible history.
// Only the leading reasoning projection may change; all other content,
// tool pairing and request options remain intact.
func (request Request) RestoreAssistantThinking(index int, blocks ...ReasoningContent) (Request, error) {
	if index < 0 || index >= len(request.messages) || len(blocks) == 0 {
		return request, ErrInvalidReasoning
	}
	m := request.messages[index]
	if m.Role() != RoleAssistant {
		return request, ErrInvalidReasoning
	}
	var original, visible strings.Builder
	for _, block := range blocks {
		if !block.IsValid() || (block.ReasoningKind() != ReasoningThinking && block.ReasoningKind() != ReasoningRedacted && block.ReasoningKind() != ReasoningSummary) {
			return request, ErrInvalidReasoning
		}
		original.WriteString(block.Text())
	}
	consumed := 0
	for consumed < len(m.contents) {
		old, ok := m.contents[consumed].(ReasoningContent)
		if !ok {
			break
		}
		if old.ReasoningKind() != ReasoningSummary {
			return request, ErrInvalidReasoning
		}
		visible.WriteString(old.Text())
		consumed++
	}
	if original.String() != visible.String() {
		return request, ErrInvalidReasoning
	}
	// Do not accept non-leading visible summaries: their order would change.
	for _, part := range m.contents[consumed:] {
		if _, ok := part.(ReasoningContent); ok {
			return request, ErrInvalidReasoning
		}
	}
	contents := make([]Content, 0, len(blocks)+len(m.contents)-consumed)
	for _, block := range blocks {
		contents = append(contents, block)
	}
	contents = append(contents, m.contents[consumed:]...)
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

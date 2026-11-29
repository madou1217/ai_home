package openaichatcompletionsapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/contracts/chatcompat"
	"github.com/madou1217/ai_home/core/inference"
)

var errChatReasoningConflict = errors.New("invalid or conflicting chat reasoning compatibility option")

// applyChatReasoningCompatibility supports the explicit non-thinking mode
// for clients without a native none setting. Never discard existing reasoning
// history or override a contradictory request-level intent.
func applyChatReasoningCompatibility(headers http.Header, request inference.Request) (inference.Request, error) {
	values := headers.Values(chatcompat.ReasoningHeader)
	if len(values) == 0 {
		return request, nil
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) != chatcompat.ReasoningNone {
		return request, errChatReasoningConflict
	}
	if reasoning, ok := request.Reasoning(); ok && (reasoning.Mode() != inference.ReasoningModeEffort || reasoning.Effort() != inference.ReasoningEffortNone) {
		return request, errChatReasoningConflict
	}
	for _, message := range request.Messages() {
		for _, content := range message.Contents() {
			if _, ok := content.(inference.ReasoningContent); ok {
				return request, errChatReasoningConflict
			}
		}
	}
	reasoning, err := inference.NewEffortReasoning(inference.ReasoningEffortNone, "")
	if err != nil {
		return request, err
	}
	return request.ReplaceReasoning(&reasoning), nil
}

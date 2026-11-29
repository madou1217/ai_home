package providercli

import (
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/contracts/chatcompat"
	"github.com/madou1217/ai_home/core/providers"
)

// Only the managed gateway path calls this function. Native direct launches
// retain their vendor configuration. The option never changes models.json.
func applyGatewayChatCompatibility(providerID string, env []string) ([]string, error) {
	mode, present := environmentValue(env, chatcompat.ReasoningEnv)
	if !present || strings.TrimSpace(mode) == "" {
		return env, nil
	}
	if !providers.IsCodeBuddyFamilyProvider(providerID) || strings.TrimSpace(mode) != chatcompat.ReasoningNone {
		return nil, fmt.Errorf("%w: %s=none requires a CodeBuddy-family gateway launch", ErrInvalidRunRequest, chatcompat.ReasoningEnv)
	}
	headers, ok := environmentValue(env, "CODEBUDDY_CUSTOM_HEADERS")
	if !ok || strings.TrimSpace(headers) == "" {
		return nil, ErrInvalidRunRequest
	}
	for _, line := range strings.Split(headers, "\n") {
		name, _, _ := strings.Cut(line, ":")
		if strings.EqualFold(strings.TrimSpace(name), chatcompat.ReasoningHeader) {
			return nil, ErrInvalidRunRequest
		}
	}
	env = setEnvironmentValue(env, "CODEBUDDY_CUSTOM_HEADERS", headers+"\n"+chatcompat.ReasoningHeader+": "+chatcompat.ReasoningNone)
	return unsetEnvironmentValue(env, chatcompat.ReasoningEnv), nil
}

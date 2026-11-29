package providercli

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/contracts/chatcompat"
	"github.com/madou1217/ai_home/core/providers"
)

// Only the managed gateway path calls this function. Native direct launches
// retain their vendor configuration. Neither option changes models.json.
func applyGatewayChatCompatibility(providerID string, env []string) ([]string, error) {
	mode, _ := environmentValue(env, chatcompat.ReasoningEnv)
	continuity, _ := environmentValue(env, chatcompat.ContinuityEnv)
	mode = strings.TrimSpace(mode)
	continuity = strings.TrimSpace(continuity)
	if mode == "" && continuity == "" {
		return env, nil
	}
	if !providers.IsCodeBuddyFamilyProvider(providerID) || (mode != "" && mode != chatcompat.ReasoningNone) || (continuity != "" && continuity != "1" && continuity != chatcompat.DeepSeekUnsigned) || (mode != "" && continuity != "") {
		return nil, fmt.Errorf("%w: use either %s=none or %s=1/deepseek-unsigned with a CodeBuddy-family gateway launch", ErrInvalidRunRequest, chatcompat.ReasoningEnv, chatcompat.ContinuityEnv)
	}
	headers, ok := environmentValue(env, "CODEBUDDY_CUSTOM_HEADERS")
	if !ok || strings.TrimSpace(headers) == "" {
		return nil, ErrInvalidRunRequest
	}
	pinned := false
	for _, line := range strings.Split(headers, "\n") {
		name, value, _ := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if strings.EqualFold(name, chatcompat.ReasoningHeader) || strings.EqualFold(name, chatcompat.ContinuityHeader) || strings.EqualFold(name, chatcompat.ModeHeader) || strings.EqualFold(name, chatcompat.CheckpointHeader) {
			return nil, ErrInvalidRunRequest
		}
		if strings.EqualFold(name, "X-Account-Ref") && strings.TrimSpace(value) != "" {
			pinned = true
		}
	}
	if continuity != "" {
		if !pinned {
			return nil, fmt.Errorf("%w: thinking continuity requires an explicit gateway account", ErrInvalidRunRequest)
		}
		var scope [16]byte
		if _, err := rand.Read(scope[:]); err != nil {
			return nil, err
		}
		headers += "\n" + chatcompat.ContinuityHeader + ": " + hex.EncodeToString(scope[:])
		if continuity == chatcompat.DeepSeekUnsigned {
			headers += "\n" + chatcompat.ModeHeader + ": " + chatcompat.DeepSeekUnsigned
		}
	} else {
		headers += "\n" + chatcompat.ReasoningHeader + ": " + chatcompat.ReasoningNone
	}
	env = setEnvironmentValue(env, "CODEBUDDY_CUSTOM_HEADERS", headers)
	env = unsetEnvironmentValue(env, chatcompat.ReasoningEnv)
	return unsetEnvironmentValue(env, chatcompat.ContinuityEnv), nil
}

package providercli

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/madou1217/ai_home/core/usageledger"
)

// A new run is generated for each gateway process launch, not for each
// model request. Preserve the existing account pin and authentication headers.
func geminiRunEnvironment(env []string) ([]string, string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, "", err
	}
	id := "ar_" + hex.EncodeToString(nonce[:])
	previous, _ := environmentValue(env, "GEMINI_CLI_CUSTOM_HEADERS")
	var parts []string
	for _, part := range strings.Split(previous, ",") {
		key, _, _ := strings.Cut(part, ":")
		if strings.EqualFold(strings.TrimSpace(key), usageledger.AgentRunHeader) || strings.TrimSpace(part) == "" {
			continue
		}
		parts = append(parts, strings.TrimSpace(part))
	}
	parts = append(parts, usageledger.AgentRunHeader+": "+id)
	return setEnvironmentValue(env, "GEMINI_CLI_CUSTOM_HEADERS", strings.Join(parts, ", ")), id, nil
}

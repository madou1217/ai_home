package providercli

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/adapters/codex/clilaunch"
)

// newAgentRunID is process-local accounting metadata, never a routing key.
func newAgentRunID() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return "ar_" + hex.EncodeToString(nonce[:]), nil
}

// codexRunArguments uses the existing managed provider config namespace.
// These overrides are inserted by the same subcommand-aware resolver as
// the other gateway settings. Do not change WebSocket or auth preferences.
func codexRunArguments(id string) []string {
	return []string{"-c", fmt.Sprintf("model_providers.%s.http_headers.%s=%q", clilaunch.ManagedProviderKey, usageledger.AgentRunHeader, id)}
}

// A new run is generated for each gateway process launch, not for each
// model request. Preserve the existing account pin and authentication headers.
func geminiRunEnvironment(env []string) ([]string, string, error) {
	id, err := newAgentRunID()
	if err != nil {
		return nil, "", err
	}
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

package clilaunch

import "github.com/madou1217/ai_home/application/providerlaunch"

// GatewayStrategy configures the Gemini CLI as a client of AIH Server.
// Gemini's deprecated upstream account pool is intentionally not re-enabled.
type GatewayStrategy struct{}

var _ providerlaunch.GatewayStrategy = (*GatewayStrategy)(nil)

func NewGatewayStrategy() *GatewayStrategy  { return &GatewayStrategy{} }
func (*GatewayStrategy) ProviderID() string { return providerID }

func (*GatewayStrategy) Build(target providerlaunch.GatewayTarget) (providerlaunch.GatewayStrategyResult, error) {
	if !target.IsValid() {
		return providerlaunch.GatewayStrategyResult{}, ErrBuildLaunchContext
	}
	endpoint := target.Endpoint()
	values := map[string]string{
		"GEMINI_API_KEY":                endpoint.RevealClientKey(),
		"GOOGLE_API_KEY":                endpoint.RevealClientKey(),
		"GEMINI_BASE_URL":               endpoint.BaseURL(),
		"GOOGLE_GEMINI_BASE_URL":        endpoint.BaseURL(),
		"GOOGLE_GENAI_USE_GCA":          "false",
		"GOOGLE_GENAI_USE_VERTEXAI":     "false",
		"GEMINI_CLI_USE_COMPUTE_ADC":    "false",
		"CLOUD_SHELL":                   "false",
		"GEMINI_DEFAULT_AUTH_TYPE":      "gemini-api-key",
		"GEMINI_API_KEY_AUTH_MECHANISM": "x-goog-api-key",
		"GOOGLE_GENAI_API_VERSION":      "v1beta",
		"GEMINI_CLI_CUSTOM_HEADERS":     "X-AIH-Client: gemini",
	}
	if ref, ok := target.PinnedAccount(); ok {
		values["GEMINI_CLI_CUSTOM_HEADERS"] += ", X-Account-Ref: " + ref.String()
	}
	unset := make([]string, 0, len(inheritedCredentialKeys))
	for _, key := range inheritedCredentialKeys {
		// Preserve the administrator settings path; runtime checks its auth policy.
		if key == "GEMINI_CLI_SYSTEM_SETTINGS_PATH" {
			continue
		}
		if _, ok := values[key]; !ok {
			unset = append(unset, key)
		}
	}
	patch, err := providerlaunch.NewEnvironmentPatch(values, unset)
	if err != nil {
		return providerlaunch.GatewayStrategyResult{}, err
	}
	return providerlaunch.NewGatewayStrategyResult(providerlaunch.GatewayStrategyResultInput{ProviderID: providerID, Binary: binaryName, Environment: patch})
}

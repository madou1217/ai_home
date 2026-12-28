package providercli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/leasedtemp"
)

const (
	zcodeGatewayMarkerEnv     = "AIH_ZCODE_GATEWAY"
	zcodeGatewayClientKeyEnv  = "AIH_ZCODE_GATEWAY_CLIENT_KEY"
	zcodeGatewayBaseURLEnv    = "AIH_ZCODE_GATEWAY_BASE_URL"
	zcodeGatewayAccountRefEnv = "AIH_ZCODE_GATEWAY_ACCOUNT_REF"
)

var (
	errZCodeGatewayConfig       = errors.New("ZCode Gateway 临时 provider 配置创建失败")
	errZCodeGatewayModelMissing = errors.New("ZCode Gateway 缺少模型选择")
)

// prepareZCodeGatewayPersonalConfig writes a fully isolated personal provider
// document using only Gateway credentials and the validated requested model.
// The leased file is private to this process and removed on every exit path.
func prepareZCodeGatewayPersonalConfig(environment []string, model string) ([]string, func(), error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil, nil, errZCodeGatewayModelMissing
	}
	apiKey, _ := environmentValue(environment, zcodeGatewayClientKeyEnv)
	baseURL, _ := environmentValue(environment, zcodeGatewayBaseURLEnv)
	accountRef, _ := environmentValue(environment, zcodeGatewayAccountRefEnv)
	if strings.TrimSpace(apiKey) == "" || strings.TrimSpace(baseURL) == "" {
		return nil, nil, errZCodeGatewayConfig
	}

	apiConfig := map[string]any{
		"type":    "anthropic-messages",
		"baseUrl": strings.TrimRight(strings.TrimSpace(baseURL), "/"),
	}
	if accountRef = strings.TrimSpace(accountRef); accountRef != "" {
		apiConfig["headers"] = map[string]string{"X-Account-Ref": accountRef}
	}
	document := map[string]any{
		"schemaVersion": 1,
		"config": map[string]any{
			"providerConfigRules": map[string]any{
				"providerRules": []any{map[string]any{
					"providerId":   "aih-gateway",
					"providerName": "AIH Gateway",
					"config": map[string]any{
						"group":            "standard-personal",
						"access":           map[string]any{"type": "api-key", "apiKey": apiKey},
						"api":              apiConfig,
						"personalModelIds": []string{model},
					},
				}},
			},
			"modelConfigRules": map[string]any{
				"providerModelRules":       []any{},
				"manualProviderModelRules": []any{},
			},
			"defaultModelSelection": map[string]any{"providerId": "aih-gateway", "modelId": model},
		},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, nil, errZCodeGatewayConfig
	}
	dir, lease, err := leasedtemp.Create(leasedtemp.ZCodeGateway, "relay-")
	if err != nil {
		return nil, nil, errZCodeGatewayConfig
	}
	cleanup := func() { _ = leasedtemp.Release(dir, lease) }
	root := filepath.Join(dir, ".zcode", "v2")
	if err := os.MkdirAll(root, 0o700); err != nil {
		cleanup()
		return nil, nil, errZCodeGatewayConfig
	}
	privatePath := filepath.Join(root, "provider_config.json")
	if err := os.WriteFile(privatePath, encoded, 0o600); err != nil {
		cleanup()
		return nil, nil, errZCodeGatewayConfig
	}
	// Isolate ZCode's credentials, session database and other mutable state as
	// well as its provider config. A relay cannot read or rewrite the user's
	// persistent ZCode profile or concurrent TUI data.
	environment = setEnvironmentValue(environment, "ZCODE_DATA_BASE_DIR", dir)
	environment = setEnvironmentValue(environment, "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE", privatePath)
	for _, name := range []string{
		zcodeGatewayMarkerEnv, zcodeGatewayClientKeyEnv, zcodeGatewayBaseURLEnv, zcodeGatewayAccountRefEnv,
		ZCodeGatewayModelEnv,
	} {
		environment = unsetEnvironmentValue(environment, name)
	}
	return environment, cleanup, nil
}

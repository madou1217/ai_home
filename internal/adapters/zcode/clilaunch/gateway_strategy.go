package clilaunch

import (
	"fmt"

	"github.com/madou1217/ai_home/application/providerlaunch"
)

const (
	gatewayMarkerEnv     = "AIH_ZCODE_GATEWAY"
	gatewayClientKeyEnv  = "AIH_ZCODE_GATEWAY_CLIENT_KEY"
	gatewayBaseURLEnv    = "AIH_ZCODE_GATEWAY_BASE_URL"
	gatewayAccountRefEnv = "AIH_ZCODE_GATEWAY_ACCOUNT_REF"
)

// GatewayStrategy marks a task-scoped ZCode config to be materialized by the
// Provider Runtime. The runtime creates the personal provider config in a
// private temporary directory and removes it when the CLI exits.
type GatewayStrategy struct{}

var _ providerlaunch.GatewayStrategy = (*GatewayStrategy)(nil)

func NewGatewayStrategy() *GatewayStrategy  { return &GatewayStrategy{} }
func (*GatewayStrategy) ProviderID() string { return providerID }

func (*GatewayStrategy) Build(target providerlaunch.GatewayTarget) (providerlaunch.GatewayStrategyResult, error) {
	if !target.IsValid() {
		return providerlaunch.GatewayStrategyResult{}, fmt.Errorf("%w: ZCode Gateway target 无效", ErrBuildLaunchContext)
	}
	endpoint := target.Endpoint()
	values := map[string]string{
		gatewayMarkerEnv:    "1",
		gatewayClientKeyEnv: endpoint.RevealClientKey(),
		gatewayBaseURLEnv:   endpoint.BaseURL(),
	}
	unset := []string{
		"ZCODE_PERSONAL_PROVIDER_CONFIG_FILE", "ZCODE_DATA_BASE_DIR", "ZCODE_CREDENTIAL_SECRET",
		"ZCODE_CREDENTIAL_SECRET_FILE", "ZCODE_CREDENTIALS_FILE", "ZCODE_API_KEY", "ZCODE_BASE_URL",
	}
	if ref, pinned := target.PinnedAccount(); pinned {
		values[gatewayAccountRefEnv] = ref.String()
	} else {
		unset = append(unset, gatewayAccountRefEnv)
	}
	patch, err := providerlaunch.NewEnvironmentPatch(values, unset)
	if err != nil {
		return providerlaunch.GatewayStrategyResult{}, fmt.Errorf("%w: ZCode Gateway 环境无效", ErrBuildLaunchContext)
	}
	return providerlaunch.NewGatewayStrategyResult(providerlaunch.GatewayStrategyResultInput{
		ProviderID:  providerID,
		Binary:      binaryName,
		Environment: patch,
	})
}

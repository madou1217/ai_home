package worknative

import (
	"context"
	"net/http"
	"os"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

// PrepareConnectorGateway uses the Server's own inference endpoint. Numeric
// aliases are scoped to the selected provider and resolved before MCP policy,
// account headers and terminal identity use the canonical account reference.
func (s *Service) PrepareConnectorGateway(ctx context.Context, agent, account string) (chatruntime.NativeLaunchPlan, error) {
	if s == nil || ctx == nil {
		return chatruntime.NativeLaunchPlan{}, unavailable()
	}
	target, err := s.GetTarget(ctx, agent, chatruntime.GatewayRuntimeScope)
	if err != nil {
		return chatruntime.NativeLaunchPlan{}, err
	}
	gateway, err := s.gatewayTarget()
	if err != nil {
		return chatruntime.NativeLaunchPlan{}, err
	}
	if account != "" && account != chatruntime.GatewayRuntimeScope {
		request := accountapp.LaunchSelectionRequest{ProviderID: agent}
		if ref, err := accountcore.ParseAccountRef(account); err == nil {
			request.AccountRef = ref
		} else if alias, err := accountcore.ParseCLIAccountID(account); err == nil {
			request.CLIAccountID = alias
		} else {
			return chatruntime.NativeLaunchPlan{}, chatruntime.NewError("connector_account_invalid", http.StatusBadRequest, nil)
		}
		selection, err := s.selector.Resolve(ctx, request)
		if err != nil {
			return chatruntime.NativeLaunchPlan{}, selectionError(err)
		}
		ref := selection.Account().Ref()
		gateway, err = providerlaunch.NewGatewayTarget(gateway.Endpoint(), ref)
		if err != nil {
			return chatruntime.NativeLaunchPlan{}, unavailable()
		}
		target.AccountRef = ref.String()
	}
	env := map[string]string{"HOME": s.opts.HostHomeDir, "USERPROFILE": s.opts.HostHomeDir}
	for _, name := range strings.Fields("PATH USER LOGNAME SHELL LANG LC_ALL LC_CTYPE TMPDIR TMP TEMP SystemRoot ComSpec PATHEXT WINDIR APPDATA LOCALAPPDATA XDG_RUNTIME_DIR SSL_CERT_FILE SSL_CERT_DIR") {
		if value, ok := os.LookupEnv(name); ok {
			env[environmentKey(name)] = value
		}
	}
	return s.gatewayPlan(chatruntime.NativeLaunchRequest{Target: target, CommandName: agent}, gateway, env)
}

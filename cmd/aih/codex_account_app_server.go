package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexappconfig"
	"github.com/madou1217/ai_home/internal/runtime/codexgateway"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const codexGatewayFallbackKeyEnv = "AIH_CODEX_GATEWAY_FALLBACK_API_KEY"

// newCodexAccountAppServerStarter gives `aih codex` and `aih codex <id>` the
// same local app-server as the hooked native `codex`: thread/list passes the
// rewrite layer (project scope + history scope) and thread/resume preserves the
// thread's persisted model_provider. Direct launch is kept for explicit
// permission overrides (remote TUIs reject them on resume/fork), -p/--profile,
// or AIH_CODEX_FLAGS tuiLocalRemote=0.
func newCodexAccountAppServerStarter(stderr io.Writer) providercli.CodexLocalAppServerStarter {
	return func(ctx context.Context, accountRef, path string, args, env []string) (providercli.CodexLocalAppServer, bool, error) {
		envMap := environmentSliceMap(env)
		if localAppServerDisabled(envMap, args) || codexappconfig.HasPermissionOverrides(args) {
			return providercli.CodexLocalAppServer{}, false, nil
		}
		appArgs, appEnv := withFallbackAIHServerProvider(ctx, accountRef, args, env, envMap)
		proxy, err := startLocalAppServer(ctx, path, appArgs, appEnv, accountRef, false, stderr)
		if err != nil {
			return providercli.CodexLocalAppServer{}, false, err
		}
		return providercli.CodexLocalAppServer{
			RemoteURL: proxy.RemoteURL,
			TokenEnv:  localRemoteTokenEnv,
			Token:     proxy.Token,
			Release:   proxy.Close,
		}, true, nil
	}
}

// withFallbackAIHServerProvider defines model_providers.aih_server on the
// app-server (without changing the default model_provider="openai") for OAuth
// account projections whose private config.toml has no [model_providers.aih_server].
// That lets `aih codex <id>` resume an aih_server thread and pins its turns to
// the same account via X-Account-Ref, using a dedicated env var so OPENAI_API_KEY
// never interferes with built-in openai OAuth.
func withFallbackAIHServerProvider(ctx context.Context, accountRef string, args, env []string, envMap map[string]string) ([]string, []string) {
	ref := strings.TrimSpace(accountRef)
	if ref == "" || hasAIHServerProviderConfig(args, envMap) {
		return args, env
	}
	aiHome := resolveAIHomePath(envMap)
	if aiHome == "" {
		return args, env
	}
	lookup := func(key string) (string, bool) {
		value, ok := envMap[key]
		return value, ok
	}
	connection, err := codexgateway.Read(ctx, aiHome, lookup)
	if err != nil || strings.TrimSpace(connection.BaseURL) == "" || strings.TrimSpace(connection.APIKey()) == "" {
		return args, env
	}
	fallbackArgs := append(append([]string(nil), args...),
		"-c", fmt.Sprintf("model_providers.%s.name=%q", codexappconfig.AIHProviderKey, "AIH Server"),
		"-c", fmt.Sprintf("model_providers.%s.base_url=%s", codexappconfig.AIHProviderKey, connection.BaseURL),
		"-c", fmt.Sprintf("model_providers.%s.wire_api=responses", codexappconfig.AIHProviderKey),
		"-c", fmt.Sprintf("model_providers.%s.env_key=%s", codexappconfig.AIHProviderKey, codexGatewayFallbackKeyEnv),
		"-c", fmt.Sprintf("model_providers.%s.request_max_retries=0", codexappconfig.AIHProviderKey),
		"-c", fmt.Sprintf("model_providers.%s.stream_max_retries=2", codexappconfig.AIHProviderKey),
		"-c", fmt.Sprintf("model_providers.%s.http_headers.X-Account-Ref=%s", codexappconfig.AIHProviderKey, ref),
	)
	fallbackEnv := replaceEnv(append([]string(nil), env...), codexGatewayFallbackKeyEnv, connection.APIKey())
	return fallbackArgs, fallbackEnv
}

func hasAIHServerProviderConfig(args []string, envMap map[string]string) bool {
	prefix := "model_providers." + codexappconfig.AIHProviderKey + "."
	for _, token := range args {
		trimmed := strings.TrimSpace(token)
		if strings.Contains(trimmed, prefix) || strings.Contains(trimmed, "model_provider="+codexappconfig.AIHProviderKey) {
			return true
		}
	}
	codexHome := strings.TrimSpace(envMap["CODEX_HOME"])
	if codexHome == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), "[model_providers."+codexappconfig.AIHProviderKey+"]")
}

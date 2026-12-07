package main

import (
	"context"
	"io"

	"github.com/madou1217/ai_home/internal/runtime/codexappconfig"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

// newCodexAccountAppServerStarter gives `aih codex <id>` the same local
// app-server as the hooked native `codex`: thread/list passes the rewrite layer
// so project scope and the account's history scope apply. It keeps the direct
// launch for the same reasons as runCodexDefaultCLI: explicit permission
// overrides (remote TUIs reject them on resume/fork), -p/--profile, or
// AIH_CODEX_FLAGS tuiLocalRemote=0.
func newCodexAccountAppServerStarter(stderr io.Writer) providercli.CodexLocalAppServerStarter {
	return func(ctx context.Context, accountRef, path string, args, env []string) (providercli.CodexLocalAppServer, bool, error) {
		if localAppServerDisabled(environmentSliceMap(env), args) || codexappconfig.HasPermissionOverrides(args) {
			return providercli.CodexLocalAppServer{}, false, nil
		}
		proxy, err := startLocalAppServer(ctx, path, args, env, accountRef, stderr)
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

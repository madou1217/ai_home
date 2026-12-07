package providercli

import (
	"context"
	"fmt"
	"strings"
)

// CodexLocalAppServer is an AIH-owned app-server serving one interactive TUI.
type CodexLocalAppServer struct {
	// RemoteURL is the loopback ws:// address passed to `codex --remote`.
	RemoteURL string
	// TokenEnv names the variable carrying the per-launch bearer token.
	TokenEnv string
	// Token is the per-launch bearer token; it travels only via environment.
	Token string
	// Release stops the server after the TUI exits.
	Release func()
}

// CodexLocalAppServerStarter starts the app-server for an explicit account
// launch. ok=false keeps the direct launch (for example permission overrides,
// a profile or tuiLocalRemote=0), mirroring the hooked native `codex` path.
type CodexLocalAppServerStarter func(ctx context.Context, accountRef, path string, args, env []string) (CodexLocalAppServer, bool, error)

// routeCodexTUI sends an interactive account TUI through the AIH app-server so
// thread/list passes the same rewrite layer (project scope, history scope) as
// the native `codex` command. Non-TUI subcommands and explicit --remote keep
// the direct launch. A start failure falls back to the direct launch.
func (runner *Runner) routeCodexTUI(ctx context.Context, providerID, accountRef, path string, args, env []string) ([]string, []string, func()) {
	if providerID != "codex" || !runner.interactive || runner.codexLocalAppServer == nil {
		return args, env, nil
	}
	if _, subcommand := codexSubcommand(args); subcommand != "" && subcommand != "resume" && subcommand != "fork" {
		return args, env, nil
	}
	for _, argument := range args {
		value := strings.TrimSpace(argument)
		if value == "--" {
			break
		}
		if value == "--remote" || strings.HasPrefix(value, "--remote=") || value == "--help" || value == "-h" || value == "--version" || value == "-V" {
			return args, env, nil
		}
	}
	server, ok, err := runner.codexLocalAppServer(ctx, accountRef, path, args, env)
	if err != nil {
		_, _ = fmt.Fprintf(runner.stderr, "[aih] 本地 app-server 启动失败，改为直接启动 Codex：%v\n", err)
		return args, env, nil
	}
	if !ok {
		return args, env, nil
	}
	routed, err := codexRemoteArguments(args, server.RemoteURL)
	if err != nil || server.TokenEnv == "" {
		if server.Release != nil {
			server.Release()
		}
		return args, env, nil
	}
	routed = insertAfterRemoteURL(routed, "--remote-auth-token-env", server.TokenEnv)
	routedEnv := append(append([]string(nil), env...), server.TokenEnv+"="+server.Token)
	return routed, routedEnv, server.Release
}

func insertAfterRemoteURL(args []string, flag, value string) []string {
	for index := 0; index+1 < len(args); index++ {
		if args[index] == "--remote" {
			result := make([]string, 0, len(args)+2)
			result = append(result, args[:index+2]...)
			result = append(result, flag, value)
			return append(result, args[index+2:]...)
		}
	}
	return args
}

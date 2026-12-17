package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/codex/clilaunch"
	"github.com/madou1217/ai_home/internal/host/codexlocalappserver"
)

const localRemoteTokenEnv = "AIH_CODEX_LOCAL_REMOTE_TOKEN"

type localAppServer struct {
	RemoteURL string
	Token     string
	server    *codexlocalappserver.Server
	cleanup   func()
	closeOnce sync.Once
}

// startLocalAppServer 在当前 aih-go 进程内以 goroutine 启动本地 Codex app-server 代理，
// 不再额外 fork 独立的 aih-server 子进程。
func startLocalAppServer(ctx context.Context, upstream string, cliArgs []string, env []string, accountRef string, fallbackToDefault bool, stderr io.Writer) (*localAppServer, error) {
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	config := codexlocalappserver.Config{
		Command:   upstream,
		Args:      append([]string{"app-server"}, append(extractLocalConfigArgs(cliArgs), "--listen", "stdio://")...),
		Cwd:       cwd,
		AuthToken: token,
		InjectCwd: true,
	}
	envMap := environmentSliceMap(env)
	if strings.TrimSpace(envMap[clilaunch.RemoteSessionEnv]) != "" {
		// The Connector grant and MCP context belong to this one execution.
		// Its stdio backend must exit with the TUI's connection.
		pooled := false
		config.Pooled = &pooled
	}
	if strings.TrimSpace(envMap["AIH_TMUX_WRAPPED"]) == "1" && strings.TrimSpace(envMap["TMUX_PANE"]) != "" {
		// Window collaboration proves a CLI command belongs to its pane by
		// walking the kernel process ancestry back to that pane. A pooled
		// app-server is shared across terminals and inherits the first
		// launcher's environment, so an AIH-managed tmux window must keep
		// its own app-server process instead of borrowing a shared backend.
		pooled := false
		config.Pooled = &pooled
	}
	if scope := resolveCodexHistoryScope(ctx, env, accountRef, fallbackToDefault, stderr); scope != nil {
		config.CurrentAccountOnly = scope
	}
	server, err := codexlocalappserver.Start(ctx, config, env)
	if err != nil {
		return nil, err
	}
	proxy := &localAppServer{
		RemoteURL: fmt.Sprintf("ws://127.0.0.1:%d", server.Port),
		Token:     token,
		server:    server,
	}
	// 登记 token，让 TUI 断线提示里的重连命令在新 shell 中可用。
	if cleanup, cleanupErr := publishLocalAppServerToken(env, proxy.RemoteURL, token); cleanupErr != nil {
		_, _ = fmt.Fprintf(stderr, "[aih] 未能登记本地 app-server token：%v\n", cleanupErr)
	} else {
		proxy.cleanup = cleanup
	}
	return proxy, nil
}

func (proxy *localAppServer) Close() {
	if proxy == nil {
		return
	}
	proxy.closeOnce.Do(func() {
		if proxy.cleanup != nil {
			proxy.cleanup()
		}
		if proxy.server != nil {
			proxy.server.Close()
		}
	})
}

// extractLocalConfigArgs 把 TUI 参数里 codex app-server 能接受的配置项提取出来。
func extractLocalConfigArgs(args []string) []string {
	result := make([]string, 0)
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		if token == "--" {
			break
		}
		flag := token
		value := ""
		inline := false
		if strings.HasPrefix(token, "--") {
			if cut := strings.Index(token, "="); cut > 0 {
				flag, value, inline = token[:cut], token[cut+1:], true
			}
		}
		switch flag {
		case "-c", "--config", "--enable", "--disable":
			if !inline {
				if index+1 >= len(args) {
					continue
				}
				value = args[index+1]
				index++
			}
			result = append(result, flag, value)
		case "-m", "--model":
			if !inline {
				if index+1 >= len(args) {
					continue
				}
				value = args[index+1]
				index++
			}
			result = append(result, "-c", "model="+strconv.Quote(value))
		}
	}
	return result
}

func localAppServerDisabled(env map[string]string, args []string) bool {
	for _, token := range args {
		if token == "--" {
			break
		}
		if token == "-p" || token == "--profile" || strings.HasPrefix(token, "--profile=") {
			return true
		}
	}
	flags := splitCodexFlags(env["AIH_CODEX_FLAGS"])
	return flags["tuiLocalRemote"] == "0"
}

func splitCodexFlags(raw string) map[string]string {
	values := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return values
}

func randomToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

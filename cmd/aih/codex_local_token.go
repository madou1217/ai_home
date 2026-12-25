package main

import (
	"errors"
	"os"
	"strings"

	"github.com/madou1217/ai_home/internal/host/codexlocalappserver"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
)

// 本文件维护 AIH 本地 app-server 的 per-launch token 登记薄封装；
// 存储契约与枚举逻辑已统一收口到 internal/host/codexlocalappserver/registry.go。

func aiHomeFromEnv(env []string) string {
	values := map[string]string{}
	for _, entry := range env {
		if key, value, ok := strings.Cut(entry, "="); ok {
			values[key] = value
		}
	}
	lookup := func(key string) (string, bool) {
		val, ok := values[key]
		return val, ok
	}
	dir, err := projectedhome.ResolveAIHome(lookup, nil)
	if err != nil {
		return ""
	}
	return dir
}

// publishLocalAppServerToken 原子写入当前 app-server 的 token 及可选 tmux 坐标，返回只移除自身的清理函数。
func publishLocalAppServerToken(env []string, endpoint, token string) (func(), error) {
	tmuxSocket, tmuxSession := currentTmuxCoordinates()
	envMap := environmentSliceMap(env)
	return codexlocalappserver.PublishLocalServer(aiHomeFromEnv(env), codexlocalappserver.LocalServerRecord{
		URL:         endpoint,
		Token:       token,
		ParentPID:   os.Getpid(),
		TmuxSocket:  tmuxSocket,
		TmuxSession: tmuxSession,
		TmuxPane:    strings.TrimSpace(envMap["TMUX_PANE"]),
	})
}

func currentTmuxCoordinates() (socket, session string) {
	if len(os.Args) >= 5 && os.Args[1] == tmuxPaneCommand {
		if strings.HasPrefix(os.Args[3], "aih-tmux-") && strings.HasPrefix(os.Args[4], "p-") {
			return os.Args[3], os.Args[4]
		}
	}
	return "", ""
}

// resolveLocalAppServerToken 按 URL 找回仍在运行的本地 app-server token。
func resolveLocalAppServerToken(env []string, endpoint string) (string, bool) {
	return codexlocalappserver.ResolveLocalServerToken(aiHomeFromEnv(env), endpoint)
}

func argValue(args []string, flag string) string {
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		if token == flag {
			if index+1 < len(args) {
				return strings.TrimSpace(args[index+1])
			}
			return ""
		}
		if strings.HasPrefix(token, flag+"=") {
			return strings.TrimSpace(strings.TrimPrefix(token, flag+"="))
		}
	}
	return ""
}

// withLocalRemoteToken 为显式 `--remote` 的调用补上 AIH 本地 token。
// 非本地端点或 token 环境变量已有值时原样返回。
func withLocalRemoteToken(env []string, args []string) ([]string, error) {
	endpoint := argValue(args, "--remote")
	envName := argValue(args, "--remote-auth-token-env")
	if endpoint == "" || envName == "" {
		return env, nil
	}
	if value, ok := localEnvValue(env, envName); ok && strings.TrimSpace(value) != "" {
		return env, nil
	}
	token, ok := resolveLocalAppServerToken(env, endpoint)
	if !ok {
		return nil, errors.New("本地 app-server 已退出或未登记（" + endpoint + "）：请重新启动 codex 会话，或在原终端继续")
	}
	injected := append([]string{}, env...)
	injected = append(injected, envName+"="+token)
	return injected, nil
}

func localEnvValue(env []string, name string) (string, bool) {
	prefix := name + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix), true
		}
	}
	return "", false
}

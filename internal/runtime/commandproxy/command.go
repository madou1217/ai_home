// Package commandproxy prepares a single local process for cooperative proxy
// use. It does not run a shell, change system settings, or retry the command.
package commandproxy

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/updateproxy"
)

// WinGet ignores proxy environment variables and drops userinfo from --proxy.
// Only it needs a temporary unauthenticated loopback port; the management
// lease itself is still authenticated. Never put an upstream secret in argv.
func IsWinGet(executable string) bool {
	return runtime.GOOS == "windows" && strings.EqualFold(filepath.Base(executable), "winget.exe")
}

// Prepare is called after the CLI has resolved the selector. The management
// channel belongs to the parent; even helper commands get a scrubbed environment.
func Prepare(ctx context.Context, argv []string, base map[string]string, endpoint string) (*exec.Cmd, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("缺少外部命令")
	}
	env, err := updateproxy.Environment(base, endpoint)
	if err != nil {
		return nil, err
	}
	for name := range env {
		switch strings.ToUpper(name) {
		case "AIH_SERVER_MANAGEMENT_KEY", "AIH_SERVER_API_KEY", "AIH_GATEWAY_API_KEY", "AIH_COMMAND_PROXY", "AIH_TASK_PROXY_ANONYMOUS":
			delete(env, name)
		default:
			if upper := strings.ToUpper(name); runtime.GOOS == "windows" && name != upper && (strings.HasPrefix(upper, "GIT_") || upper == "AIH_TASK_PROXY" || upper == "AIH_PROXY_EXECUTABLE") {
				if _, ok := env[upper]; !ok {
					env[upper] = env[name]
				}
				delete(env, name)
			}
		}
	}
	for _, key := range []string{"ftp_proxy", "FTP_PROXY", "PIP_PROXY", "CARGO_HTTP_PROXY", "YARN_HTTP_PROXY", "YARN_HTTPS_PROXY"} {
		env[key] = endpoint
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(argv[0])), ".exe")
	args := argv[1:]
	switch name {
	case "winget":
		if runtime.GOOS == "windows" {
			proxy, _ := url.Parse(endpoint)
			if proxy.User != nil {
				return nil, errors.New("WinGet 不支持含凭据的代理 URL，请改用 AIH 代理节点")
			}
			for _, arg := range args {
				flag, _, _ := strings.Cut(arg, "=")
				if strings.EqualFold(flag, "--no-proxy") || strings.EqualFold(flag, "--proxy") {
					return nil, errors.New("WinGet 代理参数冲突，请只在 aih 层指定 --proxy")
				}
			}
			args = append(args, "--proxy", endpoint)
		}
	case "apt", "apt-get", "aptitude":
		// Let APT read authenticated URLs from http[s]_proxy, not process argv.
		proxy, _ := url.Parse(endpoint) // validated by updateproxy.Environment
		if proxy.User == nil {
			args = append([]string{"-o", "Acquire::http::Proxy=" + endpoint, "-o", "Acquire::https::Proxy=" + endpoint}, args...)
		}
	case "git", "ssh", "scp", "sftp":
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		env["AIH_PROXY_EXECUTABLE"] = filepath.ToSlash(self)
		if runtime.GOOS == "windows" {
			// Git for Windows uses SHELL to execute ProxyCommand. SSH sessions
			// may set it to cmd.exe, which interprets the byte stream as input.
			for key := range env {
				if strings.EqualFold(key, "SHELL") && strings.EqualFold(filepath.Base(env[key]), "cmd.exe") {
					delete(env, key)
				}
			}
			if strings.ContainsAny(self, "\"%$`\r\n") {
				return nil, errors.New("当前 aih 路径含 OpenSSH 无法安全传递的字符")
			}
		}
		if name == "git" {
			if err := configureGit(ctx, env, argv, endpoint); err != nil {
				return nil, err
			}
		} else {
			args = append(sshOptions(env), args...)
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], args...)
	cmd.Env = environment(env)
	configureCancellation(cmd)
	return cmd, nil
}

func environment(values map[string]string) []string {
	entries := make([]string, 0, len(values))
	for name, value := range values {
		entries = append(entries, name+"="+value)
	}
	return entries
}

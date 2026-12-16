package commandproxy

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
)

var errCustomSSH = errors.New("检测到自定义 Git SSH 命令，无法安全合并代理；请将身份参数放入 OpenSSH 的 Host 配置后再试")

// A URL-specific http.<url>.proxy or remote.<name>.proxy wins over http.proxy,
// even over -c http.proxy. Override matching keys in memory, never on disk.
func configureGit(ctx context.Context, env map[string]string, argv []string, endpoint string) error {
	// Never discard an identity, a host key policy or a non-OpenSSH wrapper.
	if env["GIT_SSH"] != "" || env["GIT_SSH_COMMAND"] != "" || (env["GIT_SSH_VARIANT"] != "" && env["GIT_SSH_VARIANT"] != "ssh") {
		return errCustomSSH
	}
	proxy, err := url.Parse(endpoint)
	if err != nil {
		return errors.New("无效的 Git 代理地址")
	}
	if proxy.User != nil && strings.Contains(strings.ToLower(env["GIT_CONFIG_PARAMETERS"]), "credential.") && strings.Contains(strings.ToLower(env["GIT_CONFIG_PARAMETERS"]), ".helper") {
		return errCustomCredential
	}
	keys, err := gitProxyKeys(ctx, argv, env, proxy.User != nil)
	if err != nil {
		return err
	}
	count := 0
	if raw := env["GIT_CONFIG_COUNT"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 65535 {
			return errors.New("无效的 GIT_CONFIG_COUNT")
		}
		count = n
	}
	appendConfig := func(key, value string) {
		index := strconv.Itoa(count)
		env["GIT_CONFIG_KEY_"+index] = key
		env["GIT_CONFIG_VALUE_"+index] = value
		count++
	}
	for _, key := range append(keys, "http.proxy") {
		appendConfig(key, endpoint)
	}
	// Git asks the credential helper to persist even short-lived proxy
	// passwords. Exclude only this proxy endpoint, never the remote host.
	if proxy.User != nil {
		proxy.User = nil
		appendConfig("credential."+proxy.String()+".helper", "")
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(count)
	// Git runs GIT_SSH_COMMAND through a shell. Quote each option;
	// the proxy URL and credentials travel only in the environment.
	parts := []string{"ssh"}
	for _, option := range sshOptions(env) {
		parts = append(parts, "'"+strings.ReplaceAll(option, "'", `'\''`)+"'")
	}
	env["GIT_SSH_COMMAND"] = strings.Join(parts, " ")
	env["GIT_SSH_VARIANT"] = "ssh"
	return nil
}

func gitSSHSetting(setting string) bool {
	key, _, _ := strings.Cut(setting, "=")
	return strings.EqualFold(key, "core.sshcommand") || strings.EqualFold(key, "ssh.variant")
}

var errCustomCredential = errors.New("带认证的代理不能与命令行 credential.helper 覆盖一起使用，以免保存临时密码；仓库的正常凭据配置不受影响")

func gitConfigConflict(setting string, authenticated bool) error {
	if gitSSHSetting(setting) {
		return errCustomSSH
	}
	key, _, _ := strings.Cut(strings.ToLower(setting), "=")
	if authenticated && strings.HasPrefix(key, "credential.") && strings.HasSuffix(key, ".helper") {
		return errCustomCredential
	}
	return nil
}

// gitProbeArgs keeps only repository location options. Never forward an action
// or a user-supplied config value to the read-only git config probe. Clone has
// its own -c/--config options, including after the repository argument.
func gitProbeArgs(rest []string, authenticated bool) ([]string, error) {
	var args []string
	clone := false
	for len(rest) > 0 {
		arg := rest[0]
		rest = rest[1:]
		switch {
		case arg == "--":
			return args, nil
		case !clone && arg == "clone":
			clone = true
		case !clone && !strings.HasPrefix(arg, "-"):
			return args, nil
		case !clone && (arg == "-C" || arg == "--git-dir" || arg == "--work-tree") && len(rest) > 0:
			args = append(args, arg, rest[0])
			rest = rest[1:]
		case !clone && (strings.HasPrefix(arg, "-C") || strings.HasPrefix(arg, "--git-dir=") || strings.HasPrefix(arg, "--work-tree=")):
			args = append(args, arg)
		case (arg == "-c" || arg == "--config-env" || arg == "--config") && len(rest) > 0:
			if err := gitConfigConflict(rest[0], authenticated); err != nil {
				return nil, err
			}
			rest = rest[1:]
		default:
			for _, prefix := range []string{"-c", "--config-env=", "--config="} {
				if value, ok := strings.CutPrefix(arg, prefix); ok {
					if err := gitConfigConflict(value, authenticated); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return args, nil
}

func gitProxyKeys(ctx context.Context, argv []string, env map[string]string, authenticated bool) ([]string, error) {
	args, err := gitProbeArgs(argv[1:], authenticated)
	if err != nil {
		return nil, err
	}
	args = append(args, "config", "--null", "--name-only", "--get-regexp", `^((http|remote)\..+\.proxy|core\.sshcommand|ssh\.variant)$`)
	cmd := exec.CommandContext(ctx, argv[0], args...)
	cmd.Env = environment(env)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // no matching config
	}
	if err != nil {
		return nil, errors.New("无法读取 Git 代理配置，未运行命令")
	}
	var keys []string
	for key := range bytes.SplitSeq(out, []byte{0}) {
		if gitSSHSetting(string(key)) {
			return nil, errCustomSSH
		}
		if len(key) != 0 {
			keys = append(keys, string(key))
		}
	}
	return keys, nil
}

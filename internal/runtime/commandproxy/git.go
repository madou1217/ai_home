package commandproxy

import (
	"bytes"
	"context"
	"errors"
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
	keys, err := gitProxyKeys(ctx, argv, env)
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
	for _, key := range append(keys, "http.proxy") {
		index := strconv.Itoa(count)
		env["GIT_CONFIG_KEY_"+index] = key
		env["GIT_CONFIG_VALUE_"+index] = endpoint
		count++
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(count)
	// Git runs GIT_SSH_COMMAND through a shell. Only constant OpenSSH arguments
	// go in that string; both the proxy URL and binary path travel in the env.
	parts := []string{"ssh"}
	for _, option := range sshOptions() {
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

// gitProbeArgs keeps only repository location options. Never forward an action
// or a user-supplied config value to the read-only git config probe. Clone has
// its own -c/--config options, including after the repository argument.
func gitProbeArgs(rest []string) ([]string, error) {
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
			if gitSSHSetting(rest[0]) {
				return nil, errCustomSSH
			}
			rest = rest[1:]
		default:
			for _, prefix := range []string{"-c", "--config-env=", "--config="} {
				if value, ok := strings.CutPrefix(arg, prefix); ok && gitSSHSetting(value) {
					return nil, errCustomSSH
				}
			}
		}
	}
	return args, nil
}

func gitProxyKeys(ctx context.Context, argv []string, env map[string]string) ([]string, error) {
	args, err := gitProbeArgs(argv[1:])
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

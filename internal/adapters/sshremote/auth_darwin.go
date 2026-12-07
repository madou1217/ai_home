//go:build darwin

package sshremote

import (
	"context"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

// dialSSHAgent connects to SSH_AUTH_SOCK on macOS. When SSH_AUTH_SOCK is
// absent from the process environment (e.g. launchd daemons or GUI apps),
// it falls back to `launchctl getenv SSH_AUTH_SOCK`. An explicitly empty
// SSH_AUTH_SOCK="" is respected as agent disabled.
func dialSSHAgent() (net.Conn, error) {
	socket, set := os.LookupEnv("SSH_AUTH_SOCK")
	socket = strings.TrimSpace(socket)
	if !set {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		out, err := exec.CommandContext(ctx, "/bin/launchctl", "getenv", "SSH_AUTH_SOCK").Output()
		cancel()
		if err == nil {
			socket = strings.TrimSpace(string(out))
		}
	}
	if socket == "" {
		return nil, newError(CodeAgentUnavailable, "SSH_AUTH_SOCK 未设置，agent 认证不可用", nil)
	}
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return nil, newError(CodeAgentUnavailable, "无法连接 ssh-agent", err)
	}
	return conn, nil
}

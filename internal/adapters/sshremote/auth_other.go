//go:build !darwin && !windows

package sshremote

import (
	"net"
	"os"
	"strings"
	"time"
)

func dialSSHAgent() (net.Conn, error) {
	socket := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	if socket == "" {
		return nil, newError(CodeAgentUnavailable, "SSH_AUTH_SOCK 未设置，agent 认证不可用", nil)
	}
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return nil, newError(CodeAgentUnavailable, "无法连接 ssh-agent", err)
	}
	return conn, nil
}

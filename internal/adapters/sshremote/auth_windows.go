//go:build windows

package sshremote

import (
	"net"
	"os"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

const windowsOpenSSHAgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialSSHAgent connects to the Windows OpenSSH ssh-agent named pipe
// (`\\.\pipe\openssh-ssh-agent`) via go-winio when SSH_AUTH_SOCK is unset, or
// to the explicitly configured pipe/unix socket when set. An explicitly empty
// SSH_AUTH_SOCK="" disables agent auth.
func dialSSHAgent() (net.Conn, error) {
	socket, set := os.LookupEnv("SSH_AUTH_SOCK")
	socket = strings.TrimSpace(socket)
	if set && socket == "" {
		return nil, newError(CodeAgentUnavailable, "SSH_AUTH_SOCK 未设置，agent 认证不可用", nil)
	}
	timeout := 2 * time.Second
	if socket == "" {
		socket = windowsOpenSSHAgentPipe
	}
	if strings.HasPrefix(socket, `\\.\pipe\`) || strings.HasPrefix(socket, `//./pipe/`) {
		conn, err := winio.DialPipe(socket, &timeout)
		if err != nil {
			return nil, newError(CodeAgentUnavailable, "无法连接 Windows ssh-agent 命名管道", err)
		}
		return conn, nil
	}
	conn, err := net.DialTimeout("unix", socket, timeout)
	if err != nil {
		return nil, newError(CodeAgentUnavailable, "无法连接 ssh-agent", err)
	}
	return conn, nil
}

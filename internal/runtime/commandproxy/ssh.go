package commandproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/managedproxy"
	"github.com/madou1217/ai_home/internal/runtime/updateproxy"
)

// ConnectCommand is a stdio helper for OpenSSH ProxyCommand. No management
// credentials, config lookups or external netcat dependency are needed here.
const ConnectCommand = "__proxy-connect"

func sshOptions(env map[string]string) []string {
	if runtime.GOOS == "windows" {
		// Native Win32 OpenSSH launches the program without a POSIX shell.
		// Use a validated, quoted absolute path accepted by it and MSYS ssh.
		return []string{"-o", `ProxyCommand="` + env["AIH_PROXY_EXECUTABLE"] + `" ` + ConnectCommand + ` "%h" "%p"`, "-o", "ControlPath=none"}
	}
	// Do not attach to a multiplexed connection established outside this task.
	return []string{"-o", `ProxyCommand="$AIH_PROXY_EXECUTABLE" ` + ConnectCommand + ` '%h' '%p'`, "-o", "ControlPath=none"}
}

func Connect(ctx context.Context, args []string) error {
	raw := os.Getenv("AIH_TASK_PROXY")
	if _, err := updateproxy.Environment(nil, raw); err != nil {
		return err
	}
	if len(args) != 2 || args[0] == "" || strings.ContainsAny(args[0], " \r\n\t/@") {
		return errors.New("无效的 SSH 代理目标")
	}
	host, port := args[0], args[1]
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return errors.New("无效的 SSH 代理端口")
	}
	// The managed public egress accepts ports 80/443. GitHub explicitly
	// provides its SSH service on 443; host key verification stays in OpenSSH.
	if strings.EqualFold(host, "github.com") && port == "22" {
		host, port = "ssh.github.com", "443"
	}
	proxy, _ := url.Parse(raw)
	conn, err := managedproxy.ProxyDial(ctx, proxy, net.JoinHostPort(host, port))
	if err != nil {
		return fmt.Errorf("SSH 代理连接失败: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	done := make(chan error, 2)
	go func() { _, err := io.Copy(conn, os.Stdin); done <- err }()
	go func() { _, err := io.Copy(os.Stdout, conn); done <- err }()
	return <-done
}

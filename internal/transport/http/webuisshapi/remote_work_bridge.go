package webuisshapi

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// Work has already prepared a checkpoint in the Go server. Keep SSH there,
// and use the existing stdio shim to carry MCP, not a second SSH client. A
// private per-turn socket accepts no target, credentials or URL from the shim.
func prepareWorkMCP(parent context.Context, options RemoteToolOptions, target remoteToolTarget, pool *webuiremoteworkspace.Transports) (map[string]any, func(), error) {
	if pool == nil || !mcpBridgeSupported() || readMCPBridgeSharingMode(options.AIHomeDir) == serverconfig.MCPBridgeSharingOff {
		return prepareDirectRemoteMCP(options.AIHomeDir, options.WorkspaceID)
	}
	dial, err := pool.BoundDial(parent, target.connection, options.HostHomeDir)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp(filepath.Join(options.AIHomeDir, "run"), "work-")
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, "mcp.sock")
	// Long home directories may exceed sockaddr_un. Only fall back before
	// launch, never after a command has been sent.
	if len(path) >= 104 {
		_ = os.Remove(dir)
		return prepareDirectRemoteMCP(options.AIHomeDir, options.WorkspaceID)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		_ = os.Remove(dir)
		return nil, nil, err
	}
	token := rand.Text()
	server, remove, err := writeRemoteMCPLaunch(options.AIHomeDir, map[string]any{"bridgeSocket": path, "sessionToken": token}, true)
	if err != nil {
		_ = listener.Close()
		_ = os.Remove(dir)
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	cleanup := sync.OnceFunc(func() {
		_ = listener.Close()
		_ = os.Remove(dir)
		remove()
	})
	context.AfterFunc(ctx, cleanup)
	root := target.root
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			serveWorkShim(ctx, conn, token, func(request context.Context, name string, args map[string]any) map[string]any {
				return callWorkTool(request, options, root, dial, name, args)
			})
		}
	}()
	return server, func() {
		cancel()
		cleanup()
	}, nil
}

func serveWorkShim(ctx context.Context, conn net.Conn, token string, call workToolCall) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), 8*1024*1024)
	var registration mcpBridgeRegistration
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &registration) != nil || registration.Type != "register" ||
		subtle.ConstantTimeCompare([]byte(token), []byte(registration.Token)) != 1 {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	serveWorkStream(ctx, conn, scanner, call)
}

func callWorkTool(ctx context.Context, options RemoteToolOptions, root string, dial webuiremoteworkspace.DialFunc, name string, args map[string]any) map[string]any {
	// Bound even non-shell calls, including a stuck channel open. run_command
	// additionally enforces its own execution timeout, starting after dial.
	limit := webuiremoteworkspace.OperationTimeout
	if name == "run_command" {
		limit += remoteMaxCmdTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if invalid := validateRemoteToolInput(name, args); invalid != nil {
		return invalid
	}
	target, err := loadRemoteToolHost(ctx, options)
	if err != nil || target.root != root {
		return remoteToolError("workspace_changed", "远程工作区已变化或不可用，请重新连接")
	}
	runner, err := dial(ctx, target.connection, options.HostHomeDir)
	if err != nil {
		return remoteToolFailure(err)
	}
	defer runner.Close()
	client, ok := runner.(webuiremoteworkspace.ToolRunner)
	if !ok {
		return remoteToolError("unsupported_remote", "远程工作区工具不可用")
	}
	dialect, err := webuiremoteworkspace.DetectDialect(ctx, client)
	if err != nil {
		return remoteToolFailure(err)
	}
	if dialect == webuiremoteworkspace.DialectPowerShell {
		dialect = "windows"
	}
	host := &remoteToolHost{client: client, root: root, dialect: dialect}
	return host.call(ctx, name, args)
}

package webuisshapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

func claudeRemoteArgs(server map[string]any, instructions string) []string {
	config, _ := json.Marshal(map[string]any{
		"mcpServers": map[string]any{remoteAgentMCPName: server},
	})
	return []string{
		"--mcp-config", string(config),
		"--disallowedTools", strings.Join(remoteAgentLocalTools, ","),
		"--append-system-prompt", instructions,
	}
}

// NewClaudeWorkspaceTools binds Work to the same SSH tool bridge as a remote
// terminal. Validate locally; only an actual tool call needs an SSH round trip.
func NewClaudeWorkspaceTools(aiHomeDir, hostHomeDir string, pool *webuiremoteworkspace.Transports) chatruntime.ClaudeWorkspaceTools {
	return func(ctx context.Context, workspaceID, workspaceKey, accountRef string, fullAccess bool) ([]string, func(), error) {
		enabled, err := mcpEnabledForSession(aiHomeDir, accountRef, "claude", false, nil)
		if err != nil || !enabled {
			return nil, nil, chatruntime.NewErrorWithMessage("remote_workspace_mcp_required", http.StatusConflict,
				"当前账号的 MCP 策略未授权远程工作区工具。", nil)
		}
		options := RemoteToolOptions{AIHomeDir: aiHomeDir, HostHomeDir: hostHomeDir, WorkspaceID: workspaceID}
		target, err := loadRemoteToolHost(ctx, options)
		if err != nil {
			return nil, nil, chatruntime.NewErrorWithMessage("remote_workspace_unavailable", http.StatusConflict,
				"远程工作区或 SSH 连接配置不可用，请检查工作区绑定。", nil)
		}
		bound, err := webuiremoteworkspace.BindTransport(ctx, pool, aiHomeDir, hostHomeDir, target.connection)
		if err != nil || (workspaceKey != "" && workspaceKey != bound.WorkspaceKey(workspaceID, target.root)) {
			return nil, nil, chatruntime.NewErrorWithMessage("workspace_binding_changed", http.StatusConflict,
				"远程工作区或 SSH 连接已变化，请重新确认工作区。", nil)
		}
		if _, err := webuiremoteworkspace.EnsureShadowDir(aiHomeDir, workspaceID); err != nil {
			return nil, nil, chatruntime.NewError("remote_workspace_shadow_unavailable", http.StatusServiceUnavailable, nil)
		}
		server, cleanup, err := prepareWorkMCP(ctx, options, target.root, bound)
		if err != nil {
			return nil, nil, chatruntime.NewError("remote_workspace_tools_unavailable", http.StatusServiceUnavailable, nil)
		}
		// Never expose the host shell, files, user hooks or unrelated MCPs to
		// the remote turn. Full access grants only this workspace's tools.
		args := claudeRemoteArgs(server, remoteAgentInstructions)
		args = append(args, "--strict-mcp-config", "--setting-sources", "", "--tools", "")
		if fullAccess {
			args = append(args, "--allowedTools", "mcp__"+remoteAgentMCPName)
		}
		return args, sync.OnceFunc(cleanup), nil
	}
}

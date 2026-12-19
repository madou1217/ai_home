package webuisshapi

import (
	"context"

	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// NewCodexWorkspaceTools uses the same SSH binding and operations as Claude.
// The private checkpoint key pins the target before the model starts its turn.
func NewCodexWorkspaceTools(aiHomeDir, hostHomeDir string, pool *webuiremoteworkspace.Transports) chatruntime.CodexRemoteToolExecutor {
	return func(ctx context.Context, workspaceID, workspaceKey, accountRef, name string, args map[string]any) ([]map[string]any, bool) {
		result := func() map[string]any {
			enabled, err := mcpEnabledForSession(aiHomeDir, accountRef, "codex", false, nil)
			if err != nil || !enabled {
				return remoteToolError("remote_workspace_mcp_required", "当前账号的 MCP 策略未授权远程工作区工具。")
			}
			options := RemoteToolOptions{AIHomeDir: aiHomeDir, HostHomeDir: hostHomeDir, WorkspaceID: workspaceID}
			target, err := loadRemoteToolHost(ctx, options)
			if err != nil {
				return remoteToolError("remote_workspace_unavailable", "远程工作区或 SSH 连接配置不可用。")
			}
			bound, err := webuiremoteworkspace.BindTransport(ctx, pool, aiHomeDir, hostHomeDir, target.connection)
			if err != nil || workspaceKey == "" || workspaceKey != bound.WorkspaceKey(workspaceID, target.root) {
				return remoteToolError("workspace_binding_changed", "远程工作区或 SSH 连接已变化，请重新确认工作区。")
			}
			return callWorkTool(ctx, options, target.root, bound.Dial, name, args)
		}()
		var content []map[string]any
		if items, ok := result["content"].([]any); ok {
			for _, item := range items {
				if value, ok := item.(map[string]any); ok {
					content = append(content, value)
				}
			}
		}
		failed, _ := result["isError"].(bool)
		return content, failed
	}
}

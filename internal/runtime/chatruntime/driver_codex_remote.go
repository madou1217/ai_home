package chatruntime

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

func (d *CodexSessionDriver) handleDynamicToolCall(active *codexActiveTurn, msg CodexJSONRPCMessage) bool {
	ctx := msg.Context
	if ctx == nil {
		ctx = context.Background()
	}
	reply := func(ctx context.Context, items []map[string]any, failed bool) {
		content := make([]map[string]any, 0, len(items))
		for _, item := range items {
			content = append(content, map[string]any{"type": "inputText", "text": asString(item["text"])})
		}
		_ = d.client.Respond(ctx, msg.ID, map[string]any{"contentItems": content, "success": !failed})
	}
	fail := func(message string) { reply(ctx, []map[string]any{{"text": message}}, true) }
	workspaceID, reserved := webuiremoteworkspace.ParseShadowProject(d.aiHomeDir, d.session.ProjectPath)
	if !reserved || workspaceID == "" {
		fail("[unknown_tool] 当前会话没有远程工作区。")
		return true
	}
	if d.remoteTools == nil {
		fail("[remote_workspace_tools_unavailable] 远程工作区工具未连接。")
		return true
	}
	name := asString(msg.Params["tool"])
	known := false
	for _, definition := range webuiremoteworkspace.ToolDefinitions() {
		known = known || definition["name"] == name
	}
	args, ok := msg.Params["arguments"].(map[string]any)
	if !known || !ok {
		fail("[invalid_remote_tool] 工具名称或参数无效。")
		return true
	}
	threadID, turnID := active.nativeAnchor()
	callID := strings.TrimSpace(asString(msg.Params["callId"]))
	if threadID == "" || turnID == "" || msg.Params["threadId"] != threadID || msg.Params["turnId"] != turnID ||
		msg.Params["namespace"] != nil || callID == "" || len(callID) > 128 || strings.ContainsAny(callID, "\x00\r\n") {
		fail("[remote_tool_identity_mismatch] 工具调用不属于当前轮次。")
		return true
	}
	active.mu.Lock()
	_, duplicate := active.remoteCalls[callID]
	if duplicate || len(active.remoteCalls) >= 4096 {
		active.mu.Unlock()
		fail("[remote_tool_replayed] 本次工具调用重复或已超出轮次限制，未再次执行。")
		return true
	}
	if active.remoteCalls == nil {
		active.remoteCalls = make(map[string]struct{})
	}
	active.remoteCalls[callID] = struct{}{}
	active.mu.Unlock()
	select {
	case d.remoteQueue <- struct{}{}:
	default:
		fail("[remote_workspace_busy] 远程工具队列已满，本次调用未执行。")
		return true
	}
	go func() {
		defer func() { <-d.remoteQueue }()
		ctx, cancel := context.WithTimeout(ctx, defaultCodexRPCTimeout)
		defer cancel()
		go func() {
			select {
			case <-active.settledCh:
				cancel()
			case <-ctx.Done():
			}
		}()
		// Serialize file operations and bound outstanding SSH calls.
		d.remoteToolMu.Lock()
		defer d.remoteToolMu.Unlock()
		if ctx.Err() != nil || active.isSettled() {
			return
		}
		readOnly := name == "read_file" || name == "list_directory" || name == "search"
		mode := strings.ToLower(active.approvalMode)
		if !readOnly && mode != "bypass" {
			if mode == "plan" {
				reply(ctx, []map[string]any{{"text": "[plan_mode] 请在实施模式下执行远程修改或命令。"}}, true)
				return
			}
			input, _ := json.Marshal(args)
			decision, err := d.remoteApprovals.Request(ctx, NativeApprovalRequest{
				RunID: active.tc.RunID, TurnID: active.tc.TurnID,
				ToolName: name, Title: "确认远程工作区操作", Detail: string(input), Input: args,
			})
			if err != nil || decision["behavior"] != "allow" {
				reply(ctx, []map[string]any{{"text": "[permission_denied] 本次远程操作未获批准。"}}, true)
				return
			}
		}
		if ctx.Err() != nil || active.isSettled() {
			return
		}
		items, failed := d.remoteTools(ctx, workspaceID, active.tc.workspaceKey, d.session.ExecutionAccountRef, name, args)
		reply(ctx, items, failed)
	}()
	return true
}

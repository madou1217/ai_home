package webuisshapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/clientkeystats"
	"github.com/madou1217/ai_home/internal/adapters/codex/clilaunch"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/remotesessions"
	"github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
)

func connectorTerminalDigest(workspace, connector, agent, account, model string) [sha256.Size]byte {
	identity, _ := json.Marshal([]string{workspace, connector, agent, account, model})
	return sha256.Sum256(identity)
}

func connectorCapabilityDigest(capabilities remoteconnector.Capabilities) string {
	normalized := remoteconnector.NormalizeCapabilities(capabilities)
	normalized.Names = nil
	data, _ := json.Marshal(normalized)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (handler *ConnectorAgentTerminalHandler) connectorGrantValid(ctx context.Context, session remotesessions.Session, capabilities string) (bool, error) {
	if session.Status != remotesessions.StatusRunning || session.ToolExpiresAt <= time.Now().UnixMilli() || session.CapabilityDigest != capabilities {
		return false, nil
	}
	return handler.grants.SessionToolTokenActive(ctx, session.WorkspaceID, session.ID)
}

func (handler *ConnectorAgentTerminalHandler) openConnectorTerminal(w http.ResponseWriter, r *http.Request, workspace workspaceconnector.Workspace, plan chatruntime.NativeLaunchPlan, model string, fresh bool, cols, rows int) {
	agent := plan.Target.Provider
	account := plan.Target.AccountRef
	if account == "" {
		account = chatruntime.GatewayRuntimeScope
	}
	digest := connectorTerminalDigest(workspace.ID, workspace.ConnectorID, agent, account, model)
	prefix := remotesessions.ConnectorTerminalKeyPrefix + hex.EncodeToString(digest[:16]) + ":"
	lock := &handler.launchLocks[int(digest[0])%len(handler.launchLocks)]
	lock.Lock()
	defer lock.Unlock()
	ctx := r.Context()
	current, found, err := handler.workspaces.Find(ctx, workspace.ID)
	if err != nil || !found || current.ConnectorID != workspace.ConnectorID {
		writeError(w, http.StatusConflict, "connector_identity_mismatch", "无法核对工作区登记。")
		return
	}
	capabilities, online := handler.liveCapabilities(workspace.ID)
	state := ""
	if current.Revoked() {
		state = "workspace_revoked"
	} else if !online {
		state = "workspace_offline"
	}
	capDigest := connectorCapabilityDigest(capabilities)
	sessions, err := handler.sessions.List(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "connector_sessions_unavailable", "无法读取已有工作区终端。")
		return
	}
	var reusable remotesessions.Session
	for _, session := range sessions {
		defaultSession := session.SessionKey == prefix+session.ID
		if session.Status == remotesessions.StatusStopped || (!defaultSession && session.SessionKey != prefix+"fresh:"+session.ID) {
			continue
		}
		active, err := handler.connectorGrantValid(ctx, session, capDigest)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "connector_grant_unavailable", "无法核对工作区工具授权。")
			return
		}
		if state != "" || !active {
			if err := handler.retireConnectorSession(ctx, session); err != nil {
				writeError(w, http.StatusServiceUnavailable, "connector_terminal_retire_failed", "无法结束已失效的工作区终端。")
				return
			}
			continue
		}
		if defaultSession && !fresh {
			reusable = session
		}
	}
	if state != "" {
		writeError(w, http.StatusConflict, state, "工作区已撤销或 Connector 当前不在线。")
		return
	}
	if session := reusable; session.ID != "" {
		result, err := handler.attachRecordedConnector(ctx, session, "", cols, rows)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "connector_terminal_attach_failed", "无法恢复原工作区终端。")
			return
		}
		if result.TermID != "" {
			writeConnectorTerminal(w, workspace, session, result, true)
			return
		}
	}
	if fresh {
		prefix += "fresh:"
	}
	session := remotesessions.Session{
		ID: remotesessions.NewSessionID(), WorkspaceID: workspace.ID, ConnectorID: workspace.ConnectorID,
		Agent: agent, Account: account, Model: model, Status: remotesessions.StatusRunning, CapabilityDigest: capDigest,
	}
	session.SessionKey = prefix + session.ID
	handler.startConnectorTerminal(w, ctx, workspace, session, plan, capabilities, cols, rows)
}

// Called with the launch lock held. A missing provider is a completed session.
func (handler *ConnectorAgentTerminalHandler) attachRecordedConnector(ctx context.Context, session remotesessions.Session, muxID string, cols, rows int) (TerminalLaunchResult, error) {
	result, failure := handler.launcher.LaunchTerminal(ctx, TerminalLaunchRequest{
		SessionKey: session.SessionKey, MuxID: muxID, File: connectorAgentBinary(session.Agent), AttachOnly: true, CompleteEnv: true, Cols: cols, Rows: rows,
	})
	if failure != nil {
		if failure.Code == "terminal_not_found" {
			return TerminalLaunchResult{}, handler.retireConnectorSession(ctx, session)
		}
		return TerminalLaunchResult{}, errors.New("connector terminal attachment unavailable")
	}
	if result.SessionKey != session.SessionKey || result.TermID == "" {
		return TerminalLaunchResult{}, errors.New("connector terminal identity mismatch")
	}
	if result.TermID != session.TermID {
		session.TermID = result.TermID
		if _, err := handler.sessions.Record(ctx, session); err != nil {
			return TerminalLaunchResult{}, err
		}
	}
	return result, nil
}

func (handler *ConnectorAgentTerminalHandler) startConnectorTerminal(w http.ResponseWriter, ctx context.Context, workspace workspaceconnector.Workspace, session remotesessions.Session, plan chatruntime.NativeLaunchPlan, capabilities remoteconnector.Capabilities, cols, rows int) {
	agent := session.Agent
	anchor := filepath.Join(handler.aiHomeDir, "run", "connector-workspaces", workspace.ID)
	if err := os.MkdirAll(anchor, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "workspace_anchor_failed", "无法创建工作区锚点目录。")
		return
	}
	token, expiresAt, err := handler.grants.IssueSessionToolToken(ctx, workspace.ID, session.ID, connectorToolTokenTTL)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "tool_token_failed", "无法签发工作区工具令牌。")
		return
	}
	contextPath := filepath.Join(handler.aiHomeDir, "run", "launch-context", "connector-tools-"+session.ID+".json")
	committed := false
	defer func() {
		if !committed {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = os.Remove(contextPath)
			_ = handler.grants.ReleaseSessionToolToken(cleanup, workspace.ID, session.ID)
		}
	}()
	toolURL := handler.selfBaseURL + remoteconnector.ToolPathFor(workspace.ID)
	binary, bridgeArgs, _, err := buildConnectorMCPLaunch(handler.aiHomeDir, workspace.ID, agent, toolURL, token, contextPath, capabilities)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "connector_bridge_unavailable", "无法准备所选 Agent 的工作区 MCP 桥接。")
		return
	}
	args := append(plan.Args, bridgeArgs...)
	env := plan.Env
	if session.Model != "" {
		modelArg := session.Model
		if agent == "codebuddy" || agent == "codebuddycn" {
			if !strings.HasPrefix(modelArg, "custom-local:") && !strings.HasPrefix(modelArg, "custom:") {
				modelArg = "custom-local:" + modelArg
			}
		}
		args = append(args, "--model", modelArg)
	}
	switch agent {
	case "codex":
		args = append(args, clilaunch.RemoteSessionArguments()...)
		env = append(env, clilaunch.RemoteSessionEnv+"="+session.ID)
	case "codebuddy", "codebuddycn":
		args = append(args, "--strict-mcp-config")
		env = appendCustomHeaderForEnv(env, codebuddyCustomHeadersEnv, clientkeystats.RemoteSessionHeader, session.ID)
	default:
		args = append(args, "--strict-mcp-config")
		env = appendCustomHeader(env, clientkeystats.RemoteSessionHeader, session.ID)
	}
	result, failure := handler.launcher.LaunchTerminal(ctx, TerminalLaunchRequest{
		SessionKey: session.SessionKey, File: binary, Args: args, Env: env, CompleteEnv: true,
		Cwd: anchor, Cols: cols, Rows: rows, Persistent: true,
	})
	if failure != nil {
		writeError(w, http.StatusServiceUnavailable, "connector_terminal_open_failed", "无法启动所选工作区终端。")
		return
	}
	if result.Reused || result.SessionKey != session.SessionKey {
		writeError(w, http.StatusConflict, "connector_terminal_identity_mismatch", "终端返回了其他会话。")
		return
	}
	session.TermID = result.TermID
	session.ToolExpiresAt = expiresAt
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := handler.sessions.Record(saveCtx, session); err != nil {
		_ = handler.stopTerminal(result.TermID, session.SessionKey)
		writeError(w, http.StatusServiceUnavailable, "connector_sessions_unavailable", "无法记录新建的工作区终端。")
		return
	}
	committed = true
	writeConnectorTerminal(w, workspace, session, result, false)
}

// StopConnectorSession releases the selected provider process and its one workspace grant.
func (handler *ConnectorAgentTerminalHandler) StopConnectorSession(ctx context.Context, session remotesessions.Session) error {
	digest := connectorTerminalDigest(session.WorkspaceID, session.ConnectorID, session.Agent, session.Account, session.Model)
	lock := &handler.launchLocks[int(digest[0])%len(handler.launchLocks)]
	lock.Lock()
	defer lock.Unlock()
	return handler.stopConnectorResources(ctx, session)
}

// RetireWorkspaceSessions immediately stops every non-stopped connector
// terminal bound to workspaceID, removes its launch-context file, releases its
// session tool grant, and marks the ledger entry stopped.
func (handler *ConnectorAgentTerminalHandler) RetireWorkspaceSessions(ctx context.Context, workspaceID string) error {
	if handler == nil || handler.sessions == nil {
		return nil
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return nil
	}
	sessions, err := handler.sessions.List(ctx)
	if err != nil {
		return err
	}
	var joined error
	for _, session := range sessions {
		if session.WorkspaceID != workspaceID || session.Status == remotesessions.StatusStopped {
			continue
		}
		digest := connectorTerminalDigest(session.WorkspaceID, session.ConnectorID, session.Agent, session.Account, session.Model)
		lock := &handler.launchLocks[int(digest[0])%len(handler.launchLocks)]
		lock.Lock()
		retireErr := handler.retireConnectorSession(ctx, session)
		lock.Unlock()
		if retireErr != nil {
			joined = errors.Join(joined, retireErr)
		}
	}
	return joined
}

func (handler *ConnectorAgentTerminalHandler) stopConnectorResources(ctx context.Context, session remotesessions.Session) error {
	if err := handler.grants.ReleaseSessionToolToken(ctx, session.WorkspaceID, session.ID); err != nil {
		return err
	}
	contextPath := filepath.Join(handler.aiHomeDir, "run", "launch-context", "connector-tools-"+session.ID+".json")
	if err := os.Remove(contextPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return handler.stopTerminal(session.TermID, session.SessionKey)
}

func (handler *ConnectorAgentTerminalHandler) retireConnectorSession(ctx context.Context, session remotesessions.Session) error {
	if err := handler.stopConnectorResources(ctx, session); err != nil {
		return err
	}
	_, err := handler.sessions.Close(ctx, session.ID)
	return err
}

func writeConnectorTerminal(w http.ResponseWriter, workspace workspaceconnector.Workspace, session remotesessions.Session, result TerminalLaunchResult, reused bool) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "sessionId": session.ID, "sessionKey": session.SessionKey,
		"termId": result.TermID, "reused": reused, "durable": result.Durable,
		"workspaceId": workspace.ID, "connectorId": workspace.ConnectorID, "agent": session.Agent,
		"account": session.Account, "model": session.Model, "rootLabel": workspace.RootLabel,
		"label": workspace.Label + " · " + session.Agent, "toolExpiresAt": session.ToolExpiresAt,
	})
}

package webuisshapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/remotesessions"
	"github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
)

const (
	ConnectorAgentTerminalPath = remoteconnector.AgentTerminalPath
	connectorToolTokenTTL      = 12 * time.Hour
	maxConnectorBodyBytes      = 16 * 1024
)

type ConnectorWorkspaceReader interface {
	Find(context.Context, string) (workspaceconnector.Workspace, bool, error)
}

// RemoteSessionRecorder is the canonical remote execution ledger.
type RemoteSessionRecorder interface {
	List(context.Context) ([]remotesessions.Session, error)
	Find(context.Context, string) (remotesessions.Session, bool, error)
	Close(context.Context, string) (remotesessions.Session, error)
	Record(context.Context, remotesessions.Session) (remotesessions.Session, error)
}

type ConnectorGatewayPreparer interface {
	PrepareConnectorGateway(context.Context, string, string) (chatruntime.NativeLaunchPlan, error)
}

type ConnectorTerminalGrants interface {
	IssueSessionToolToken(context.Context, string, string, time.Duration) (string, int64, error)
	ReleaseSessionToolToken(context.Context, string, string) error
	SessionToolTokenActive(context.Context, string, string) (bool, error)
}

type ConnectorAgentTerminalDependencies struct {
	Authorizer Authorizer
	Workspaces ConnectorWorkspaceReader
	// LiveCapabilities reports what the connected session declared. The tool
	// list and the agent instructions must follow the live session, not the
	// durable grant: a connector started with --no-command must not advertise
	// run_command.
	LiveCapabilities func(string) (remoteconnector.Capabilities, bool)
	Sessions         RemoteSessionRecorder
	IssueToolToken   func(context.Context, string, time.Duration) (string, int64, error)
	Grants           ConnectorTerminalGrants
	AccountModels    func(context.Context, accountcore.AccountRef) ([]accountapp.AccountModel, error)
	ServerID         func(context.Context) (string, error)
	StopTerminal     func(string, string) error
	AIHomeDir        string
	SelfBaseURL      string
	Launcher         TerminalLauncher
	Preparer         ConnectorGatewayPreparer
}

// ConnectorAgentTerminalHandler launches Codex or Claude on the AIH Server with
// an MCP bridge that forwards tool calls to one local Workspace Connector.
// AGY is rejected explicitly: PTY-only agents have no structured tool channel.
type ConnectorAgentTerminalHandler struct {
	authorizer       Authorizer
	workspaces       ConnectorWorkspaceReader
	liveCapabilities func(string) (remoteconnector.Capabilities, bool)
	sessions         RemoteSessionRecorder
	aiHomeDir        string
	selfBaseURL      string
	launcher         TerminalLauncher
	preparer         ConnectorGatewayPreparer
	grants           ConnectorTerminalGrants
	accountModels    func(context.Context, accountcore.AccountRef) ([]accountapp.AccountModel, error)
	serverID         func(context.Context) (string, error)
	stopTerminal     func(string, string) error
	launchLocks      [32]sync.Mutex
}

func NewConnectorAgentTerminalHandler(dependencies ConnectorAgentTerminalDependencies) (*ConnectorAgentTerminalHandler, error) {
	if dependencies.Authorizer == nil || dependencies.Workspaces == nil || (dependencies.Grants == nil && dependencies.IssueToolToken == nil) {
		return nil, ErrInvalidDependencies
	}
	return &ConnectorAgentTerminalHandler{
		authorizer:       dependencies.Authorizer,
		workspaces:       dependencies.Workspaces,
		liveCapabilities: dependencies.LiveCapabilities,
		sessions:         dependencies.Sessions,
		grants:           dependencies.Grants,
		accountModels:    dependencies.AccountModels,
		serverID:         dependencies.ServerID,
		stopTerminal:     dependencies.StopTerminal,
		aiHomeDir:        strings.TrimSpace(dependencies.AIHomeDir),
		selfBaseURL:      strings.TrimRight(strings.TrimSpace(dependencies.SelfBaseURL), "/"),
		launcher:         dependencies.Launcher,
		preparer:         dependencies.Preparer,
	}, nil
}

// claudeCustomHeadersEnv 是 Claude Code 支持的附加请求头环境变量（换行分隔）。
const (
	claudeCustomHeadersEnv    = "ANTHROPIC_CUSTOM_HEADERS"
	codebuddyCustomHeadersEnv = "CODEBUDDY_CUSTOM_HEADERS"
)

func connectorAgentBinary(agent string) string {
	if agent == "codebuddycn" {
		return "codebuddy"
	}
	return agent
}

// appendCustomHeader 把一条请求头并入环境里的 ANTHROPIC_CUSTOM_HEADERS。
// 账号钉选也用同一个变量，直接追加第二个同名 env 会让先写入的那条失效。
func appendCustomHeader(env []string, name, value string) []string {
	return appendCustomHeaderForEnv(env, claudeCustomHeadersEnv, name, value)
}

func appendCustomHeaderForEnv(env []string, envKey, name, value string) []string {
	envKey = strings.TrimSpace(envKey)
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	if envKey == "" || name == "" || value == "" {
		return env
	}
	line := name + ": " + value
	result := make([]string, 0, len(env)+1)
	merged := false
	for _, item := range env {
		key, existing, found := strings.Cut(item, "=")
		if !found || key != envKey {
			result = append(result, item)
			continue
		}
		merged = true
		if strings.TrimSpace(existing) == "" {
			result = append(result, envKey+"="+line)
			continue
		}
		result = append(result, envKey+"="+existing+"\n"+line)
	}
	if !merged {
		result = append(result, envKey+"="+line)
	}
	return result
}

func (handler *ConnectorAgentTerminalHandler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.workspaces == nil {
		writeError(response, http.StatusServiceUnavailable, "connector_agent_unavailable", "工作区 Connector 服务不可用。")
		return
	}
	if !handler.authorizer.Authorized(request) {
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 POST")
		return
	}
	workspaceID := strings.TrimSpace(request.PathValue("workspaceId"))
	if workspaceID == "" {
		writeError(response, http.StatusBadRequest, "workspace_not_found", "workspace id is required")
		return
	}
	var body struct {
		Native      bool     `json:"native"`
		ServerID    string   `json:"serverId"`
		ConnectorID string   `json:"connectorId"`
		Agent       string   `json:"agent"`
		Model       string   `json:"model"`
		Account     string   `json:"account"`
		NoMCP       bool     `json:"noMcp"`
		MCP         []string `json:"mcp"`
		Fresh       bool     `json:"fresh"`
		Cols        any      `json:"cols"`
		Rows        any      `json:"rows"`
	}
	if request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(request.Body, maxConnectorBodyBytes+1))
		if err != nil {
			writeError(response, http.StatusBadRequest, "invalid_request", "无法读取请求")
			return
		}
		if len(raw) > maxConnectorBodyBytes {
			writeError(response, http.StatusRequestEntityTooLarge, "invalid_request", "请求过大")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeError(response, http.StatusBadRequest, "invalid_request", "请求必须是 JSON")
				return
			}
		}
	}
	if body.Native {
		writeError(response, http.StatusConflict, "connector_native_terminal_unsupported", "原生挂载需要在 Linux Agent 主机上使用 aih workspace native。")
		return
	}
	if body.NoMCP {
		writeError(response, http.StatusConflict, "connector_workspace_mcp_required", "此终端需要工作区 MCP 桥接。")
		return
	}
	if strings.HasSuffix(request.URL.Path, "/agent-terminal/bridge") && (body.ServerID == "" || body.ConnectorID == "") {
		writeError(response, http.StatusBadRequest, "connector_target_required", "请选择 Server 和已登记的 Connector。")
		return
	}
	if body.ServerID != "" {
		if handler.serverID == nil {
			writeError(response, http.StatusServiceUnavailable, "connector_server_unavailable", "无法核对 Server 身份。")
			return
		}
		id, err := handler.serverID(request.Context())
		if err != nil || id != body.ServerID {
			writeError(response, http.StatusConflict, "connector_server_mismatch", "Server 已切换，请重新选择工作区。")
			return
		}
	}
	agent := strings.ToLower(strings.TrimSpace(body.Agent))
	if agent == "" {
		agent = "codex"
	}
	switch agent {
	case "codex", "claude", "codebuddy", "codebuddycn":
	case "agy":
		writeError(response, http.StatusConflict, "agy_remote_workspace_unsupported", "AGY 当前只有 PTY，没有结构化工具/审批通道；请先用 codex、claude 或 codebuddy。")
		return
	default:
		writeError(response, http.StatusBadRequest, "unsupported_agent", "仅支持 codex、claude、codebuddy 或 codebuddycn")
		return
	}
	workspace, found, err := handler.workspaces.Find(request.Context(), workspaceID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "workspace_read_failed", "读取工作区失败")
		return
	}
	if !found {
		writeError(response, http.StatusNotFound, "workspace_not_found", "工作区不存在")
		return
	}
	if body.ConnectorID != "" && body.ConnectorID != workspace.ConnectorID {
		writeError(response, http.StatusConflict, "connector_identity_mismatch", "工作区已更换 Connector，请重新选择。")
		return
	}
	if handler.launcher == nil || handler.preparer == nil || handler.sessions == nil || handler.grants == nil || handler.stopTerminal == nil || handler.liveCapabilities == nil || handler.selfBaseURL == "" {
		writeError(response, http.StatusServiceUnavailable, "connector_terminal_unavailable", "Server 的工作区终端或回环工具服务不可用。")
		return
	}
	plan, err := handler.preparer.PrepareConnectorGateway(request.Context(), agent, strings.TrimSpace(body.Account))
	if err != nil {
		status, code := http.StatusServiceUnavailable, "connector_gateway_unavailable"
		if detail, ok := chatruntime.AsRuntimeError(err); ok {
			status, code = detail.StatusCode, detail.Code
		}
		writeError(response, status, code, "无法用所选账号和 Agent 准备 Server 网关。")
		return
	}
	if plan.Release != nil {
		_ = plan.Release(context.WithoutCancel(request.Context()))
		writeError(response, http.StatusConflict, "connector_agent_projection_unsupported", "此工作区桥接终端需要 Server 网关启动。")
		return
	}
	if plan.Target.Mode != chatruntime.NativeExecutionGateway || plan.Target.Provider != agent || plan.BinaryName != connectorAgentBinary(agent) {
		writeError(response, http.StatusConflict, "connector_launch_mismatch", "Server 返回的启动目标与所选 Agent 不一致。")
		return
	}
	model := strings.TrimSpace(body.Model)
	if ref := plan.Target.AccountRef; ref != "" && model != "" {
		if handler.accountModels == nil {
			writeError(response, http.StatusServiceUnavailable, "connector_models_unavailable", "无法读取所选账号的模型。")
			return
		}
		models, err := handler.accountModels(request.Context(), accountcore.AccountRef(ref))
		if err != nil {
			writeError(response, http.StatusServiceUnavailable, "connector_models_unavailable", "无法读取所选账号的模型。")
			return
		}
		found := false
		for _, item := range models {
			if item.Effective() && item.ModelID().String() == model {
				found = true
				break
			}
		}
		if !found {
			writeError(response, http.StatusUnprocessableEntity, "connector_model_unavailable", "所选账号无法使用该模型。")
			return
		}
	}
	enabled, err := mcpEnabledForSession(handler.aiHomeDir, plan.Target.AccountRef, agent, false, body.MCP)
	if err != nil || !enabled {
		writeError(response, http.StatusConflict, "connector_workspace_mcp_required", "当前账号的 MCP 策略未授权工作区桥接。")
		return
	}
	handler.openConnectorTerminal(response, request, workspace, plan, model, body.Fresh, intValue(body.Cols), intValue(body.Rows))
}

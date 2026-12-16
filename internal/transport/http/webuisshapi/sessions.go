package webuisshapi

import (
	"encoding/json"
	"net/http"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
	"github.com/madou1217/ai_home/internal/runtime/terminalsession"
)

const (
	// WorkspaceSessionsPath 是 SSH 工作区持久终端状态的只读管理契约。
	WorkspaceSessionsPath = "/v1/management/webui/ssh-workspaces/sessions"
)

// SessionProbe 返回持久终端的探测状态（alive/missing/unavailable）。
type SessionProbe func(sessionKey string) string

// SessionsHandler 处理 SSH 工作区终端状态读取。
type SessionsHandler struct {
	authorizer  Authorizer
	store       WorkspaceStore
	connections Store
	probe       SessionProbe
	snapshots   func() []terminalsession.Snapshot
}

// NewSessionsHandler 创建默认失败关闭的 Handler。
func NewSessionsHandler(dependencies Dependencies, store WorkspaceStore, probe SessionProbe) (*SessionsHandler, error) {
	if dependencies.Authorizer == nil || store == nil {
		return nil, ErrInvalidDependencies
	}
	return &SessionsHandler{authorizer: dependencies.Authorizer, store: store, probe: probe}, nil
}

// NewLiveSessionsHandler reads one PTY inventory per request, without
// attaching, extending idle timeouts or probing either host's tmux server.
func NewLiveSessionsHandler(deps Dependencies, store WorkspaceStore, snapshots func() []terminalsession.Snapshot) (*SessionsHandler, error) {
	h, err := NewSessionsHandler(deps, store, nil)
	if err != nil {
		return nil, err
	}
	if deps.Store == nil || snapshots == nil {
		return nil, ErrInvalidDependencies
	}
	h.connections = deps.Store
	h.snapshots = snapshots
	return h, nil
}

type sessionView struct {
	WorkspaceID string `json:"workspaceId"`
	SessionKey  string `json:"sessionKey"`
	Alive       bool   `json:"alive"`
}

type sessionsResponseView struct {
	OK       bool          `json:"ok"`
	Sessions []sessionView `json:"sessions"`
}

// ServeHTTP 只接受 GET。
func (handler *SessionsHandler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil || handler.store == nil {
		writeError(response, http.StatusServiceUnavailable, "ssh_workspace_sessions_unavailable", "SSH 工作区终端状态服务不可用")
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	raw, found, err := handler.store.ReadWorkspaces(request.Context())
	if err != nil {
		writeError(response, http.StatusInternalServerError, "ssh_workspace_sessions_read_failed", "")
		return
	}
	var targets map[string]map[string]any
	if handler.connections != nil && found {
		targets, err = shellConnections(request.Context(), handler.connections)
		if err != nil {
			writeError(response, http.StatusInternalServerError, "ssh_connections_read_failed", "读取终端目标失败")
			return
		}
	}
	sessions, err := handler.sessionsFromWorkspaces(raw, found, targets)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "ssh_workspace_sessions_invalid", "ssh_workspaces 不是合法 JSON")
		return
	}
	writeJSON(response, http.StatusOK, sessionsResponseView{OK: true, Sessions: sessions})
}

// 只报告当前 Server 可复用的默认 SSH Shell，不含独立 Shell、AI 终端或已退出的 PTY。
func (handler *SessionsHandler) sessionsFromWorkspaces(raw string, found bool, targets map[string]map[string]any) ([]sessionView, error) {
	result := make([]sessionView, 0)
	if !found || raw == "" {
		return result, nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, err
	}
	list, ok := decoded.([]any)
	if !ok {
		return result, nil
	}
	live := make(map[string]string)
	if handler.snapshots != nil {
		for _, session := range handler.snapshots() {
			if session.Remote && session.Status == terminalsession.StatusRunning {
				live[session.Key] = session.RemoteBinding
			}
		}
	}
	for _, item := range list {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := object["id"].(string)
		if id == "" {
			continue
		}
		sessionKey := sshhost.RemoteSessionKey(id, "")
		binding := live[sessionKey]
		alive := binding != "" && binding == shellTarget(object, targets)
		if handler.probe != nil {
			alive = handler.probe(sessionKey) == "alive"
		}
		result = append(result, sessionView{
			WorkspaceID: id,
			SessionKey:  sessionKey,
			Alive:       alive,
		})
	}
	return result, nil
}

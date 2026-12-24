// Package webuisshconfigapi 提供 WebUI「~/.ssh/config 可视化维护」接口。
//
//	GET  /v1/management/webui/ssh/config       读取结构化 Host 配置与修订号
//	PUT  /v1/management/webui/ssh/config       保存可视化编辑结果（保留注释/未知指令）
//	POST /v1/management/webui/ssh/config/probe 按已保存别名或编辑草稿测试 ProxyJump 链路
//
// 写入只改主机的 ~/.ssh/config；Include/Match 段与未知指令按原文保留，
// 路径不暴露给浏览器之外的目录越界能力。
package webuisshconfigapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sshconfig"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
)

const (
	// CollectionPath 是 ~/.ssh/config 的可视化读写入口。
	CollectionPath = "/v1/management/webui/ssh/config"
	// ProbePath 按 Host 别名或草稿测试完整 SSH 链路。
	ProbePath = CollectionPath + "/probe"

	maxBodyBytes     = 1 << 20
	defaultTimeoutMs = 20000
	maxTimeoutMs     = 60000
)

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Prober 执行一次只读 SSH 探测；生产实现是 sshremote.Prober。
type Prober interface {
	Probe(ctx context.Context, config sshremote.Config, timeout time.Duration) (sshremote.ProbeResult, error)
}

// Dependencies 汇总配置编辑与探测依赖。
type Dependencies struct {
	Authorizer  Authorizer
	HostHomeDir string
	Prober      Prober
}

// Handler 处理 ~/.ssh/config 的读取、保存与链路探测。
type Handler struct {
	authorizer  Authorizer
	hostHomeDir string
	prober      Prober
	// saveMu 串行化同一进程内的读-改-写，避免两个并发保存基于同一修订号互相覆盖。
	saveMu sync.Mutex
}

// NewHandler 创建默认失败关闭的 Handler。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil {
		return nil, errors.New("SSH 配置接口缺少鉴权依赖")
	}
	hostHome := strings.TrimSpace(dependencies.HostHomeDir)
	if hostHome == "" {
		if home, err := os.UserHomeDir(); err == nil {
			hostHome = strings.TrimSpace(home)
		}
	}
	if hostHome == "" {
		return nil, errors.New("SSH 配置接口缺少主机家目录")
	}
	return &Handler{
		authorizer:  dependencies.Authorizer,
		hostHomeDir: hostHome,
		prober:      dependencies.Prober,
	}, nil
}

// Route 是本切片需要的路由模式，宿主装配时挂到 ServeMux。
type Route struct {
	Pattern string
	Handler http.Handler
}

// Routes 返回读取 / 保存 / 探测三个路由。
func (handler *Handler) Routes() []Route {
	return []Route{
		{Pattern: http.MethodGet + " " + CollectionPath, Handler: http.HandlerFunc(handler.handleGet)},
		{Pattern: http.MethodPut + " " + CollectionPath, Handler: http.HandlerFunc(handler.handleSave)},
		{Pattern: http.MethodPost + " " + ProbePath, Handler: http.HandlerFunc(handler.handleProbe)},
	}
}

type snapshotResponse struct {
	OK                bool             `json:"ok"`
	Path              string           `json:"path"`
	Exists            bool             `json:"exists"`
	Revision          string           `json:"revision"`
	Hosts             []sshconfig.Host `json:"hosts"`
	PreservedSections int              `json:"preservedSections"`
}

type saveRequest struct {
	Revision string            `json:"revision"`
	Hosts    *[]sshconfig.Host `json:"hosts"`
}

type probeRequest struct {
	Alias     string          `json:"alias"`
	Host      *sshconfig.Host `json:"host"`
	TimeoutMs int             `json:"timeoutMs"`
}

type probeResponse struct {
	OK     bool                  `json:"ok"`
	Result sshremote.ProbeResult `json:"result"`
	Chain  []sshconfig.ChainHop  `json:"chain"`
}

func (handler *Handler) authorized(response http.ResponseWriter, request *http.Request) bool {
	if handler == nil || handler.authorizer == nil || handler.hostHomeDir == "" {
		writeError(response, http.StatusServiceUnavailable, "ssh_config_unavailable", "SSH 配置服务不可用")
		return false
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return false
	}
	return true
}

func (handler *Handler) handleGet(response http.ResponseWriter, request *http.Request) {
	if !handler.authorized(response, request) {
		return
	}
	document, err := sshconfig.Open(handler.hostHomeDir)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "config_read_failed", err.Error())
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	writeJSON(response, http.StatusOK, snapshotOf(document))
}

func (handler *Handler) handleSave(response http.ResponseWriter, request *http.Request) {
	if !handler.authorized(response, request) {
		return
	}
	payload, code, message := decodeBodyObject(response, request)
	if code != "" {
		writeError(response, http.StatusBadRequest, code, message)
		return
	}
	rawHosts, present := payload["hosts"]
	if !present || rawHosts == nil {
		writeError(response, http.StatusBadRequest, "missing_hosts", "请求缺少 hosts 列表")
		return
	}
	var requestBody saveRequest
	if err := remarshal(payload, &requestBody); err != nil || requestBody.Hosts == nil {
		writeError(response, http.StatusBadRequest, "invalid_hosts", "hosts 必须是 Host 对象数组")
		return
	}
	hosts := sshconfig.NormalizeHosts(*requestBody.Hosts)
	if err := sshconfig.ValidateHosts(hosts); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_host", err.Error())
		return
	}
	handler.saveMu.Lock()
	defer handler.saveMu.Unlock()
	document, err := sshconfig.Open(handler.hostHomeDir)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "config_read_failed", err.Error())
		return
	}
	if strings.TrimSpace(requestBody.Revision) != document.Revision() {
		writeError(response, http.StatusConflict, "config_conflict", "~/.ssh/config 已被外部修改，请刷新后重试")
		return
	}
	content, err := document.Render(hosts)
	if err != nil {
		writeError(response, http.StatusConflict, "host_stale", "Host 配置项已变化，请刷新后重试")
		return
	}
	if content != document.Content() {
		if _, err := sshconfig.Save(handler.hostHomeDir, content); err != nil {
			writeError(response, http.StatusInternalServerError, "config_write_failed", err.Error())
			return
		}
	}
	updated, err := sshconfig.Open(handler.hostHomeDir)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "config_read_failed", err.Error())
		return
	}
	writeJSON(response, http.StatusOK, snapshotOf(updated))
}

func (handler *Handler) handleProbe(response http.ResponseWriter, request *http.Request) {
	if !handler.authorized(response, request) {
		return
	}
	if handler.prober == nil {
		writeError(response, http.StatusNotImplemented, "ssh_transport_unavailable", "SSH 传输端口未接线，无法探测")
		return
	}
	payload, code, message := decodeBodyObject(response, request)
	if code != "" {
		writeError(response, http.StatusBadRequest, code, message)
		return
	}
	var requestBody probeRequest
	if err := remarshal(payload, &requestBody); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request_body", "请求体字段类型无效")
		return
	}
	alias := strings.TrimSpace(requestBody.Alias)
	var draft *sshconfig.Host
	if requestBody.Host != nil {
		normalized := sshconfig.NormalizeHosts([]sshconfig.Host{*requestBody.Host})
		if err := sshconfig.ValidateHosts(normalized); err != nil {
			writeError(response, http.StatusBadRequest, "invalid_host", err.Error())
			return
		}
		draft = &normalized[0]
	} else if alias == "" {
		writeError(response, http.StatusBadRequest, "missing_target", "请提供要测试的 Host 别名")
		return
	}
	timeout := timeoutFromMs(requestBody.TimeoutMs)
	rules, err := sshconfig.LoadRules(handler.hostHomeDir)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "config_read_failed", err.Error())
		return
	}
	var resolved sshconfig.Resolved
	if draft != nil {
		resolved, err = rules.ResolveDraft(*draft)
	} else {
		resolved, err = rules.ResolveAlias(alias)
	}
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	result, err := handler.prober.Probe(request.Context(), resolved.Config, timeout)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "ssh_probe_failed", err.Error())
		return
	}
	if resolved.Chain == nil {
		resolved.Chain = []sshconfig.ChainHop{}
	}
	writeJSON(response, http.StatusOK, probeResponse{OK: true, Result: result, Chain: resolved.Chain})
}

func timeoutFromMs(value int) time.Duration {
	milliseconds := value
	if milliseconds <= 0 {
		milliseconds = defaultTimeoutMs
	}
	if milliseconds > maxTimeoutMs {
		milliseconds = maxTimeoutMs
	}
	return time.Duration(milliseconds) * time.Millisecond
}

func snapshotOf(document *sshconfig.Document) snapshotResponse {
	hosts := document.Hosts()
	if hosts == nil {
		hosts = []sshconfig.Host{}
	}
	return snapshotResponse{
		OK:                true,
		Path:              document.Path(),
		Exists:            document.Exists(),
		Revision:          document.Revision(),
		Hosts:             hosts,
		PreservedSections: document.PreservedSections(),
	}
}

func decodeBodyObject(response http.ResponseWriter, request *http.Request) (map[string]any, string, string) {
	if request.Body == nil {
		return nil, "invalid_request_body", "请求体为空"
	}
	decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes))
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return nil, "invalid_json_body", "请求体不是合法 JSON"
	}
	object, ok := payload.(map[string]any)
	if !ok || object == nil {
		return nil, "invalid_request_body", "请求体必须是 JSON 对象"
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, "invalid_json_body", "请求体包含多余内容"
	}
	return object, "", ""
}

func remarshal(payload map[string]any, target any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, target)
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func writeError(response http.ResponseWriter, status int, code string, message string) {
	body := map[string]any{"ok": false, "error": code}
	if message != "" {
		body["message"] = message
	}
	writeJSON(response, status, body)
}

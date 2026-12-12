// Package webuiruntimeapi 暴露通用插件运行态与设置读取接口。
//
//	GET  /v1/management/webui/runtime-instances
//	POST /v1/management/webui/runtime-instances/operate
//	POST /v1/management/webui/runtime-instances/logs
//	GET  /v1/management/webui/runtime-instances/config?pluginId=&instanceId=
package webuiruntimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

const (
	Path        = "/v1/management/webui/runtime-instances"
	OperatePath = Path + "/operate"
	LogsPath    = Path + "/logs"
	ConfigPath  = Path + "/config"

	maxBodyBytes = 256 * 1024
)

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(*http.Request) bool
}

// Service 是插件运行态端口。
type Service interface {
	ListRuntimeInstances(context.Context) (pluginhost.RuntimeInstanceList, error)
	OperateRuntimeInstance(context.Context, string, string, string, bool, map[string]any) (pluginhost.RuntimeOperationResult, error)
	RuntimeInstanceLogs(context.Context, string, string, int) (pluginhost.RuntimeLogs, error)
	RuntimeInstanceConfig(context.Context, string, string) (pluginhost.RuntimeInstanceConfig, error)
}

// Handler 分派运行态读取与操作。
type Handler struct {
	authorizer Authorizer
	service    Service
	mu         sync.Mutex
	generation int64
	views      map[string]*readview.View[pluginhost.RuntimeInstanceList]
}

func NewHandler(authorizer Authorizer, service Service) (*Handler, error) {
	if authorizer == nil {
		return nil, errors.New("runtime instances 接口缺少鉴权器")
	}
	return &Handler{authorizer: authorizer, service: service}, nil
}

func (h *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if h == nil || h.authorizer == nil || !h.authorizer.Authorized(request) {
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	if h.service == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin_runtime_inactive"})
		return
	}
	switch {
	case request.Method == http.MethodGet && request.URL.Path == Path:
		h.list(response, request)
	case request.Method == http.MethodPost && request.URL.Path == OperatePath:
		h.operate(response, request)
	case request.Method == http.MethodPost && request.URL.Path == LogsPath:
		h.logs(response, request)
	case request.Method == http.MethodGet && request.URL.Path == LogsPath:
		h.logs(response, request)
	case request.Method == http.MethodGet && request.URL.Path == ConfigPath:
		h.config(response, request)
	default:
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
	}
}

type filteredInventory interface {
	RuntimeInventoryKey(string) (int64, bool)
	ListRuntimeInstancesFor(context.Context, string) (pluginhost.RuntimeInstanceList, error)
}

func (h *Handler) inventory(ctx context.Context, filter string) (pluginhost.RuntimeInstanceList, error) {
	svc, ok := h.service.(filteredInventory)
	if !ok {
		return h.service.ListRuntimeInstances(ctx)
	}
	gen, known := svc.RuntimeInventoryKey(filter)
	if gen == 0 {
		return svc.ListRuntimeInstancesFor(ctx, filter)
	}
	if !known {
		return pluginhost.RuntimeInstanceList{}, nil
	}
	h.mu.Lock()
	if h.views == nil || h.generation != gen {
		h.views = make(map[string]*readview.View[pluginhost.RuntimeInstanceList])
		h.generation = gen
	}
	v := h.views[filter]
	if v == nil {
		v = new(readview.View[pluginhost.RuntimeInstanceList])
		h.views[filter] = v
	}
	h.mu.Unlock()
	result, err := v.Get(ctx, 2*time.Second, 30*time.Second, func(probe context.Context) (pluginhost.RuntimeInstanceList, error) {
		return svc.ListRuntimeInstancesFor(probe, filter)
	})
	h.mu.Lock()
	current := h.views[filter] == v
	h.mu.Unlock()
	if next, _ := svc.RuntimeInventoryKey(filter); !current || next != gen {
		return pluginhost.RuntimeInstanceList{}, errInventoryChanged
	}
	return result, err
}

var errInventoryChanged = errors.New("runtime inventory changed")

func (h *Handler) list(response http.ResponseWriter, request *http.Request) {
	filter := strings.TrimSpace(request.URL.Query().Get("pluginId"))
	ctx, cancel := readview.WaitBudget(request)
	defer cancel()
	result, err := h.inventory(ctx, filter)
	if errors.Is(err, errInventoryChanged) && ctx.Err() == nil {
		result, err = h.inventory(ctx, filter)
	}
	if ctx.Err() != nil {
		readview.Pending(response)
		return
	}
	if err != nil {
		writeServiceError(response, err)
		return
	}
	instances := result.Instances
	actions := result.Actions
	if filter != "" {
		filtered := make([]pluginhost.RuntimeInstance, 0, len(instances))
		for _, item := range instances {
			if item.PluginID == filter {
				filtered = append(filtered, item)
			}
		}
		instances = filtered
		filteredActions := make([]pluginhost.RuntimeInstanceAction, 0, len(actions))
		for _, item := range actions {
			if item.PluginID == filter {
				filteredActions = append(filteredActions, item)
			}
		}
		actions = filteredActions
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok": true, "instances": instances, "actions": actions, "warnings": result.Warnings,
	})
}

func (h *Handler) operate(response http.ResponseWriter, request *http.Request) {
	var payload struct {
		ContributionID string         `json:"contributionId"`
		InstanceID     string         `json:"instanceId"`
		Action         string         `json:"action"`
		Confirmed      bool           `json:"confirmed"`
		Values         map[string]any `json:"values"`
	}
	if !decodeBody(response, request, &payload) {
		return
	}
	defer func() { h.mu.Lock(); h.views = nil; h.mu.Unlock() }()
	result, err := h.service.OperateRuntimeInstance(
		request.Context(), payload.ContributionID, payload.InstanceID, payload.Action, payload.Confirmed, payload.Values)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": result.OK, "result": result})
}

func (h *Handler) logs(response http.ResponseWriter, request *http.Request) {
	payload := struct {
		ContributionID string `json:"contributionId"`
		InstanceID     string `json:"instanceId"`
		Lines          int    `json:"lines"`
	}{}
	if request.Method == http.MethodGet {
		payload.ContributionID = strings.TrimSpace(request.URL.Query().Get("contributionId"))
		payload.InstanceID = strings.TrimSpace(request.URL.Query().Get("instanceId"))
		payload.Lines, _ = strconv.Atoi(strings.TrimSpace(request.URL.Query().Get("lines")))
	} else if !decodeBody(response, request, &payload) {
		return
	}
	result, err := h.service.RuntimeInstanceLogs(request.Context(), payload.ContributionID, payload.InstanceID, payload.Lines)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "logs": result})
}

func (h *Handler) config(response http.ResponseWriter, request *http.Request) {
	pluginID := strings.TrimSpace(request.URL.Query().Get("pluginId"))
	instanceID := strings.TrimSpace(request.URL.Query().Get("instanceId"))
	result, err := h.service.RuntimeInstanceConfig(request.Context(), pluginID, instanceID)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "config": result})
}

func decodeBody(response http.ResponseWriter, request *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes))
	if err := decoder.Decode(target); err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload"})
		return false
	}
	return true
}

func writeServiceError(response http.ResponseWriter, err error) {
	code := "plugin_runtime_unavailable"
	detail := err.Error()
	var coded *pluginerr.Error
	if errors.As(err, &coded) && coded != nil {
		code = firstNonEmpty(coded.Code, code)
		detail = coded.Message
	}
	status := http.StatusBadRequest
	switch code {
	case "plugin_runtime_inactive", "plugin_runtime_unavailable", "plugin_state_unavailable":
		status = http.StatusServiceUnavailable
	case "app_instance_contribution_unknown", "not_installed":
		status = http.StatusNotFound
	}
	body := map[string]any{"ok": false, "error": code}
	if strings.TrimSpace(detail) != "" {
		body["detail"] = detail
	}
	writeJSON(response, status, body)
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

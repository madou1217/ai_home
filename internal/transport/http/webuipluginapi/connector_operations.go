package webuipluginapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

const connectorLimit = 4

// ConnectorOperations belongs to one host, and is joined before plugin shutdown.
type ConnectorOperations struct {
	jobs      asyncop.Group[pluginhost.NetworkConnectorOperationResult]
	inventory connectorInventory
}

func (o *ConnectorOperations) Close() {
	o.inventory.close()
	o.jobs.Close()
}

type networkConnectorOperationRequest struct {
	Action    string `json:"action"`
	Input     any    `json:"input"`
	Confirmed bool   `json:"confirmed"`
}

func (h *Handler) handleNetworkConnector(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if request.Method != http.MethodPost && request.Method != http.MethodGet {
		response.Header().Set("Allow", "GET, POST")
		writePluginErrorJSON(response, http.StatusMethodNotAllowed, "method_not_allowed", "")
		return
	}
	if h.hostService == nil {
		writePluginErrorJSON(response, http.StatusServiceUnavailable, "plugin_runtime_unavailable", "Go 插件宿主未装配")
		return
	}
	connectorID := strings.TrimSpace(request.PathValue("connectorId"))
	if connectorID == "" {
		writePluginErrorJSON(response, http.StatusBadRequest, "network_connector_required", "缺少 connectorId")
		return
	}
	q := request.URL.Query()
	ops := h.connectorOperations
	if request.Method == http.MethodGet {
		if ops == nil || len(q["operationId"]) != 1 {
			writePluginErrorJSON(response, http.StatusBadRequest, "network_connector_operation_required", "缺少操作编号")
			return
		}
		ops.respond(response, request, ops.jobs.LookupScoped(connectorID, q.Get("operationId")), 0)
		return
	}
	if q.Has("operationId") {
		writePluginErrorJSON(response, http.StatusBadRequest, "invalid_operation", "请使用 GET 查询操作进度")
		return
	}
	var body networkConnectorOperationRequest
	if err := decodeOptionalJSONBody(response, request, &body, smallBodyBytes); err != nil {
		writeDecodeError(response, err)
		return
	}
	if ops != nil && q.Get("async") == "1" && body.canDefer() {
		ops.submit(response, request, h.hostService, connectorID, body.Action, body.Confirmed)
		return
	}
	run := func(ctx context.Context) (pluginhost.NetworkConnectorOperationResult, error) {
		if ops != nil {
			defer ops.inventory.invalidate()
		}
		return h.hostService.OperateNetworkConnectorWithConfirmation(ctx, connectorID, body.Action, body.Input, body.Confirmed)
	}
	var result pluginhost.NetworkConnectorOperationResult
	var err error
	if ops == nil {
		result, err = run(request.Context())
	} else {
		result, err = ops.jobs.RunScoped(request.Context(), connectorID, connectorLimit, run)
	}
	if writeConnectorAdmissionError(response, err) {
		return
	}
	if err != nil {
		writeNetworkConnectorDomainError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, result)
}

// Only opt in input-free lifecycle commands. Configuration, login links,
// secrets and plugin-defined inputs stay on the direct request/response path.
func (body networkConnectorOperationRequest) canDefer() bool {
	if body.Input != nil {
		fields, ok := body.Input.(map[string]any)
		if !ok || len(fields) != 0 {
			return false
		}
	}
	switch body.Action {
	case "probe", "authorization-status", "verify-handshake", "install", "uninstall",
		"start", "stop", "enable", "disable", "restart", "autostart-enable", "autostart-disable",
		"daemon-start", "daemon-stop", "enable-private-routing", "restore-private-routing":
		return true
	}
	return false
}

func (o *ConnectorOperations) submit(w http.ResponseWriter, r *http.Request, host *pluginhost.Service, id, action string, confirmed bool) {
	// The domain owns the individual RPC deadlines, including installation
	// (10 min). Also bound total work, including descriptor discovery.
	job, err := o.jobs.StartScoped(id, 11*time.Minute, connectorLimit, func(ctx context.Context) (pluginhost.NetworkConnectorOperationResult, error) {
		defer o.inventory.invalidate()
		result, err := host.OperateNetworkConnectorWithConfirmation(ctx, id, action, nil, confirmed)
		if err != nil {
			// Never keep raw plugin errors, diagnostics or RPC payloads.
			return pluginhost.NetworkConnectorOperationResult{}, pluginerr.New(extractErrorCode(err), "")
		}
		// Only retain the sanitized receipt. The panel refreshes status after
		// completion; configuration and temporary authorization links do not
		// belong in an operation lookup.
		result.Status = nil
		result.Links = nil
		return result, nil
	})
	if !writeConnectorAdmissionError(w, err) {
		o.respond(w, r, job, 110*time.Millisecond)
	}
}

func writeConnectorAdmissionError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, asyncop.ErrBusy):
		writePluginErrorJSON(w, http.StatusTooManyRequests, "network_connector_busy", "已有操作进行中或操作队列已满，请先查看连接器状态")
	case errors.Is(err, asyncop.ErrExpired):
		writePluginErrorJSON(w, http.StatusServiceUnavailable, "network_connector_closed", "连接器服务已停止")
	default:
		return false
	}
	return true
}

func (o *ConnectorOperations) respond(w http.ResponseWriter, r *http.Request, job *asyncop.Job[pluginhost.NetworkConnectorOperationResult], wait time.Duration) {
	result, pending, err := o.jobs.Wait(r.Context(), job, wait)
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		writePluginErrorJSON(w, http.StatusConflict, "network_connector_expired", "操作回执无效或已过期，请核对连接器状态，勿重复提交")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, asyncop.ErrFailed):
		writePluginErrorJSON(w, http.StatusServiceUnavailable, "network_connector_incomplete", "未获得操作回执，请先核对连接器状态")
	case err != nil:
		writeNetworkConnectorDomainError(w, err)
	case pending:
		writeJSON(w, http.StatusAccepted, map[string]any{"kind": "network_connector", "pending": true, "operationId": job.ID(), "retryAfterMs": 35})
	default:
		writeJSON(w, http.StatusOK, struct {
			OperationID string `json:"operationId"`
			pluginhost.NetworkConnectorOperationResult
		}{job.ID(), result})
	}
}

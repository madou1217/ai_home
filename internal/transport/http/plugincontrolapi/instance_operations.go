package plugincontrolapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/application/plugincontrol"
	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// A publish ticket is exclusive to the host, not just to an instance. Do not
// enqueue a second state change behind the user's original confirmation.
const instancePublishLimit = 1

func (h *Handler) CloseInstanceOperations() { h.instances.Close() }

func (h *Handler) applyInstance(ctx context.Context, op plugincontrol.Operation, id string, payload json.RawMessage, expected *int64) (plugincontrol.InstanceResult, error) {
	result, err := h.operator.Apply(ctx, op, id, payload, expected)
	if err != nil {
		return plugincontrol.InstanceResult{}, instanceReceiptError(err)
	}
	if cleaner, ok := h.installer.(interface {
		Cleanup(context.Context) (plugincontrol.ArtifactCleanupResult, error)
	}); ok {
		if cleanup, err := cleaner.Cleanup(ctx); err == nil {
			result.Revision = cleanup.Revision
		}
	}
	return result, nil
}

// An RPC failure or schema validation error may include configuration values.
// Keep the public error category, never an input, ticket or raw diagnostic.
func instanceReceiptError(err error) error {
	var conflict *plugincontrol.RevisionConflictError
	if errors.As(err, &conflict) {
		return pluginerr.New(plugincontrol.CodeRevisionConflict, "插件状态已变更，请刷新后核对")
	}
	if coded, ok := pluginerr.From(err); ok {
		switch coded.Code {
		case plugincontrol.CodeConfigInvalid, "plugin_config_unsupported":
			return pluginerr.New(coded.Code, "插件配置无效，请按配置字段要求检查")
		case plugincontrol.CodePermissionsUnacknowledged:
			return pluginerr.New(coded.Code, "请先确认插件申请的权限")
		case plugincontrol.CodeRevisionConflict, plugincontrol.CodeVersionConflict, plugincontrol.CodeInUse,
			plugincontrol.CodeTicketExpired, plugincontrol.CodeTicketUnknown, plugincontrol.CodePublishBusy:
			return pluginerr.New(coded.Code, "插件状态或发布票据已变更，请刷新后核对")
		case plugincontrol.CodeNotInstalled, plugincontrol.CodeInstanceUnknown, plugincontrol.CodeVersionAmbiguous,
			plugincontrol.CodeOperationInvalid, plugincontrol.CodeStateInvalid, "plugin_id_required", "plugin_instance_id_invalid", "plugin_instance_conflict":
			return pluginerr.New(coded.Code, "请核对所选插件、版本和实例")
		case plugincontrol.CodeCandidateRejected:
			receipt := pluginerr.New(coded.Code, "插件候选未通过校验，请查看插件诊断")
			for _, item := range coded.Diagnostics {
				// A diagnostic can be an RPC object or a typed host projection.
				// Preserve only recognized codes, not their free-form details.
				var diagnostic struct {
					Code string `json:"code"`
				}
				raw, err := json.Marshal(item)
				if err != nil || json.Unmarshal(raw, &diagnostic) != nil {
					continue
				}
				switch diagnostic.Code {
				case "plugin_apply_failed", "plugin_manifest_invalid", "plugin_spec_invalid", "plugin_service_missing",
					"plugin_service_conflict", "plugin_service_version_mismatch", "plugin_dependency_cycle", "plugin_contribution_duplicate",
					plugincontrol.CodeConfigInvalid, plugincontrol.CodePermissionsUnacknowledged:
					receipt.Diagnostics = append(receipt.Diagnostics, map[string]string{"code": diagnostic.Code})
				}
				if len(receipt.Diagnostics) == 16 {
					break
				}
			}
			return receipt
		case plugincontrol.CodeStateUnavailable, plugincontrol.CodeRuntimeUnavailable,
			"plugin_runtime_inactive", "account_maintenance_busy":
			return pluginerr.New(coded.Code, "插件发布未完成，请查看插件诊断")
		}
	}
	return pluginerr.New("plugin_error", "未能确认插件启停结果，请刷新后核对状态")
}

func (h *Handler) submitInstance(w http.ResponseWriter, r *http.Request, scope string, op plugincontrol.Operation, id string, payload json.RawMessage, expected *int64) {
	run := func(ctx context.Context) (plugincontrol.InstanceResult, error) {
		return h.applyInstance(ctx, op, id, payload, expected)
	}
	if r.URL.Query().Get("async") != "1" {
		result, err := h.instances.RunScoped(r.Context(), scope, instancePublishLimit, run)
		writeInstanceReply(w, "", result, err)
		return
	}
	job, err := h.instances.StartScoped(scope, 2*time.Minute, instancePublishLimit, run)
	if err != nil {
		writeInstanceReply(w, "", plugincontrol.InstanceResult{}, err)
		return
	}
	h.pollInstance(w, r, job, 110*time.Millisecond)
}

func (h *Handler) pollInstance(w http.ResponseWriter, r *http.Request, job *asyncop.Job[plugincontrol.InstanceResult], wait time.Duration) {
	result, pending, err := h.instances.Wait(r.Context(), job, wait)
	if pending {
		writeJSON(w, http.StatusAccepted, map[string]any{"pending": true, "kind": "plugin_instance", "operationId": job.ID(), "retryAfterMs": 35})
		return
	}
	var id string
	if job != nil {
		id = job.ID()
	}
	writeInstanceReply(w, id, result, err)
}

func writeInstanceReply(w http.ResponseWriter, id string, result plugincontrol.InstanceResult, err error) {
	switch {
	case errors.Is(err, asyncop.ErrBusy):
		writeDomainError(w, http.StatusTooManyRequests, plugincontrol.CodePublishBusy, "插件正在发布或回执已满，请稍后查看当前状态")
	case errors.Is(err, asyncop.ErrExpired):
		writeDomainError(w, http.StatusConflict, "plugin_instance_expired", "操作回执已过期或不可用，请刷新后核对状态")
	case errors.Is(err, asyncop.ErrFailed), errors.Is(err, context.DeadlineExceeded):
		writeDomainError(w, http.StatusServiceUnavailable, "plugin_instance_incomplete", "未获得操作回执，请刷新后核对状态")
	case err != nil:
		writeControlError(w, err)
	default:
		writeJSON(w, http.StatusOK, struct {
			OK          bool   `json:"ok"`
			OperationID string `json:"operationId,omitempty"`
			plugincontrol.InstanceResult
		}{OK: true, OperationID: id, InstanceResult: result})
	}
}

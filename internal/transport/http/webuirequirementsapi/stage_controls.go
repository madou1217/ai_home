package webuirequirementsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// Store only the outcome of this command. In particular, do not keep a copy of
// the user's guidance, the workflow, or a board snapshot that may already be stale.
type stageReceipt struct {
	inspection *requirements.StageRecoveryPreview
	revision   int
	runID      string
	status     string
}

type stageControls = asyncop.Group[stageReceipt]

const maxStageControls = 4

// Do not retain wrapped errors: they can include workspace paths, titles or
// raw driver output. Keep the domain classification for the normal HTTP mapper.
func stageReceiptError(err error) error {
	switch {
	case errors.Is(err, requirements.ErrNotFound):
		return fmt.Errorf("%w: 找不到目标需求或阶段", requirements.ErrNotFound)
	case errors.Is(err, requirements.ErrInvalid):
		return fmt.Errorf("%w: 请核对指导、步骤范围及阶段配置", requirements.ErrInvalid)
	case errors.Is(err, requirements.ErrConflict):
		return fmt.Errorf("%w: 请核对阶段终态、修订和工作区是否仍与候选一致", requirements.ErrConflict)
	case errors.Is(err, requirements.ErrStageRecoverySave):
		return requirements.ErrStageRecoverySave
	case errors.Is(err, requirements.ErrStageEvidenceUnavailable):
		return requirements.ErrStageEvidenceUnavailable
	case errors.Is(err, requirements.ErrUnavailable):
		return fmt.Errorf("%w: 请核对阶段账号及原生执行环境", requirements.ErrUnavailable)
	default:
		return asyncop.ErrFailed
	}
}

func stageAdmissionError(w http.ResponseWriter, err error) {
	if errors.Is(err, asyncop.ErrBusy) {
		writeError(w, http.StatusTooManyRequests, "stage_busy", "阶段操作正在执行或回执已满，请刷新状态后再操作")
		return
	}
	writeError(w, http.StatusServiceUnavailable, "stage_unavailable", "阶段服务正在关闭")
}

// Only an explicit async submission may outlive its HTTP connection. The
// service still owns execution locks, request deduplication and all checks.
func (h *Handler) stageControl(w http.ResponseWriter, r *http.Request, path, id, runID, action string) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) > 1 || len(q["operationId"]) > 1 || len(q["async"]) > 1 {
		writeError(w, http.StatusBadRequest, "invalid_operation", "阶段操作参数无效")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if q.Get("operationId") == "" {
			writeError(w, http.StatusBadRequest, "invalid_operation", "缺少阶段操作编号")
			return
		}
		h.stageReply(w, r, id, h.controls.LookupScoped(path, q.Get("operationId")), 0)
		return
	case http.MethodPost:
		if len(q) != 0 && q.Get("async") != "1" && q.Get("async") != "0" {
			writeError(w, http.StatusBadRequest, "invalid_operation", "请使用 GET 查询阶段操作")
			return
		}
	default:
		methodNotAllowed(w, "GET, POST")
		return
	}

	limit := h.MaxBody
	if limit <= 0 {
		limit = 8 << 20
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	var in *requirements.StageControlInput
	if decoder.Decode(&in) != nil || in == nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json", "请提交单个有效的阶段操作对象")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	if q.Get("async") != "1" {
		// Legacy clients still need the full synchronous response. Keep it on
		// this stack only, while sharing admission and shutdown with the UI.
		var item requirements.Requirement
		var run requirements.StageRun
		var inspection requirements.StageRecoveryPreview
		var serviceErr error
		_, err := h.controls.RunScoped(r.Context(), path, maxStageControls, func(ctx context.Context) (stageReceipt, error) {
			if action == "inspect-failure" {
				inspection, serviceErr = h.Service.InspectStageFailure(ctx, id, runID, *in)
			} else {
				item, run, serviceErr = h.Service.ControlStage(ctx, id, runID, action, *in)
			}
			return stageReceipt{}, nil
		})
		if err != nil {
			stageAdmissionError(w, err)
			return
		}
		if serviceErr != nil {
			writeServiceError(w, serviceErr)
			return
		}
		if action == "inspect-failure" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requirement": map[string]any{"id": id, "executionRevision": in.ExpectedRevision}, "run": map[string]any{"id": runID, "status": requirements.StageOutcomeUnknown}, "inspection": inspection})
			return
		}
		item, run = requirements.StageControlDisplay(item, run)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requirement": item, "run": run})
		return
	}
	if strings.TrimSpace(in.RequestID) == "" || len(in.RequestID) > 160 || in.ExpectedRevision <= 0 {
		writeError(w, http.StatusUnprocessableEntity, "requirements_invalid", "请提供请求标识和目标修订")
		return
	}
	job, err := h.controls.StartScoped(path, 2*time.Minute, maxStageControls, func(ctx context.Context) (stageReceipt, error) {
		if action == "inspect-failure" {
			preview, err := h.Service.InspectStageFailure(ctx, id, runID, *in)
			if err != nil {
				return stageReceipt{}, stageReceiptError(err)
			}
			return stageReceipt{revision: in.ExpectedRevision, runID: runID, status: requirements.StageOutcomeUnknown, inspection: &preview}, nil
		}
		item, run, err := h.Service.ControlStage(ctx, id, runID, action, *in)
		if err != nil {
			return stageReceipt{}, stageReceiptError(err)
		}
		return stageReceipt{revision: item.ExecutionRevision, runID: run.ID, status: run.Status}, nil
	})
	if err != nil {
		stageAdmissionError(w, err)
		return
	}
	h.stageReply(w, r, id, job, 100*time.Millisecond)
}

func (h *Handler) stageReply(w http.ResponseWriter, r *http.Request, id string, job *asyncop.Job[stageReceipt], wait time.Duration) {
	result, pending, err := h.controls.Wait(r.Context(), job, wait)
	if pending {
		writeJSON(w, http.StatusAccepted, map[string]any{"kind": "requirement_stage", "pending": true, "operationId": job.ID(), "retryAfterMs": 50})
		return
	}
	if wait > 0 {
		h.controls.Forget(job)
	}
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		writeError(w, http.StatusGone, "operation_expired", "阶段操作回执无效或已过期，请刷新阶段记录核对，勿重复提交")
	case errors.Is(err, asyncop.ErrFailed), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusServiceUnavailable, "operation_incomplete", "无法确认阶段操作结果，请刷新阶段记录核对，勿重复提交")
	case err != nil:
		writeServiceError(w, err)
	default:
		body := map[string]any{"ok": true, "requirement": map[string]any{"id": id, "executionRevision": result.revision}, "run": map[string]any{"id": result.runID, "status": result.status}}
		if result.inspection != nil {
			body["inspection"] = result.inspection
		}
		if wait == 0 {
			body["operationId"] = job.ID()
		}
		writeJSON(w, http.StatusOK, body)
	}
}

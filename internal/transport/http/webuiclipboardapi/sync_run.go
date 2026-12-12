package webuiclipboardapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

func (h *Handler) InvalidateSyncRuns() { h.syncRuns.Clear() }
func (h *Handler) CloseSyncRuns()      { h.syncRuns.Close() }

// A manual pass is a command, never a shared observation. Both spellings use
// the same single slot, but a receipt must be read via its original route.
func (h *Handler) handleSyncRun(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if h.PrepareSync == nil || h.RunManualSync == nil {
		writeError(w, http.StatusServiceUnavailable, "clipboard_sync_unavailable", "剪贴板同步器未就绪")
		return
	}
	var job *asyncop.Job[clipboardruntime.ManualSyncTarget]
	var err error
	var wait time.Duration
	switch r.Method {
	case http.MethodPost:
		if q.Has("operationId") {
			writeError(w, http.StatusBadRequest, "invalid_operation", "请使用 GET 查询同步进度")
			return
		}
		job, err = h.submitSync(r, q.Get("async") == "1")
		wait = 110 * time.Millisecond
	case http.MethodGet:
		if len(q["operationId"]) != 1 || q.Has("async") {
			writeError(w, http.StatusBadRequest, "invalid_operation", "请提供单个同步操作编号")
			return
		}
		job = h.syncRuns.LookupScoped(r.URL.Path, q.Get("operationId"))
		if job == nil {
			err = asyncop.ErrExpired
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		return
	}
	if err == nil && job != nil {
		var pending bool
		var admitted clipboardruntime.ManualSyncTarget
		admitted, pending, err = h.syncRuns.Wait(r.Context(), job, wait)
		if pending {
			writeJSON(w, http.StatusAccepted, map[string]any{"kind": "clipboard_sync", "pending": true, "operationId": job.ID(), "retryAfterMs": 35})
			return
		}
		if err == nil {
			err = h.confirmSync(r.Context(), admitted)
		}
	}
	if err != nil {
		writeSyncRunError(w, err)
		return
	}
	result := map[string]any{"ok": true}
	if r.Method == http.MethodGet {
		result["operationId"] = job.ID()
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) submitSync(r *http.Request, async bool) (*asyncop.Job[clipboardruntime.ManualSyncTarget], error) {
	target, err := h.PrepareSync(r.Context())
	if !async && errors.Is(err, clipboardruntime.ErrSyncDisabled) {
		return nil, nil // preserve the legacy no-op on disabled sync
	}
	if err != nil {
		return nil, err
	}
	run := func(ctx context.Context) (clipboardruntime.ManualSyncTarget, error) {
		// Never store a peer's response bytes, diagnostics or credentials.
		err := h.RunManualSync(ctx, target)
		if errors.Is(err, clipboardruntime.ErrProbeChanged) {
			err = asyncop.ErrExpired
		} else if err != nil {
			err = asyncop.ErrFailed
		}
		return target, err
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if async {
		return h.syncRuns.StartScoped(r.URL.Path, 2*time.Minute, 1, run)
	}
	_, err = h.syncRuns.RunScoped(r.Context(), r.URL.Path, 1, run)
	if err == nil {
		err = h.confirmSync(r.Context(), target)
	}
	return nil, err
}

// A CLI or control-plane edit may precede the settings watcher. Re-observing
// the configuration also invalidates old receipts on a same-ID profile edit.
func (h *Handler) confirmSync(ctx context.Context, target clipboardruntime.ManualSyncTarget) error {
	if current, err := h.PrepareSync(ctx); err != nil || current != target {
		return asyncop.ErrExpired
	}
	return nil
}

func writeSyncRunError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, asyncop.ErrBusy):
		writeError(w, http.StatusTooManyRequests, "clipboard_sync_busy", "已有同步进行中或回执已满，请稍后查看同步状态")
	case errors.Is(err, asyncop.ErrExpired), errors.Is(err, clipboardruntime.ErrProbeChanged), errors.Is(err, clipboardruntime.ErrSyncDisabled), errors.Is(err, context.Canceled):
		writeError(w, http.StatusConflict, "clipboard_sync_expired", "同步未启用、目标已变更或回执已失效，请核对同步状态")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "clipboard_sync_timeout", "同步超时，请核对同步状态")
	default:
		writeError(w, http.StatusBadGateway, "clipboard_sync_failed", "剪贴板同步失败，请检查同步目标和连接状态")
	}
}

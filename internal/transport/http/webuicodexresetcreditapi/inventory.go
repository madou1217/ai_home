package webuicodexresetcreditapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/codexresetcredit"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// InventoryReads belongs to one host. Only a typed inventory may be retained,
// never an HTTP request, OAuth projection, native client or raw RPC error.
type InventoryReads struct {
	jobs asyncop.Group[*codexresetcredit.ListResult]
}

func (reads *InventoryReads) Close() error {
	reads.jobs.Close()
	return nil
}

func (h *Handler) listInventory(w http.ResponseWriter, r *http.Request, ref string) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["async"]) > 1 || (q.Has("async") && q.Get("async") != "0" && q.Get("async") != "1") ||
		len(q["operationId"]) > 1 || (q.Has("operationId") && (q.Has("async") || q.Get("operationId") == "")) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_operation", "message": "重置卡查询参数无效"})
		return
	}
	if r.Context().Err() != nil {
		return
	}
	jobs := &h.inventory.jobs
	id := q.Get("operationId")
	var result *codexresetcredit.ListResult
	var job *asyncop.Job[*codexresetcredit.ListResult]
	var wait time.Duration
	const limit = 4
	load := func(ctx context.Context) (*codexresetcredit.ListResult, error) {
		return h.service.List(ctx, ref)
	}
	switch {
	case id != "":
		job = jobs.LookupScoped(ref, id)
	case q.Get("async") == "1":
		job, err = jobs.StartScoped(ref, 30*time.Second, limit, func(ctx context.Context) (*codexresetcredit.ListResult, error) {
			inventory, err := load(ctx)
			if err != nil {
				return nil, inventoryError(err)
			}
			return inventory, nil
		})
		wait = 50 * time.Millisecond
	default:
		// A legacy caller expects a finished list, not an empty 202.
		result, err = jobs.RunScoped(r.Context(), ref, limit, load)
	}
	if err == nil && (id != "" || job != nil) {
		var pending bool
		result, pending, err = jobs.Wait(r.Context(), job, wait)
		if pending {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"kind": "codex_reset_inventory", "operationId": job.ID(), "pending": true, "retryAfterMs": 150,
			})
			return
		}
		if id == "" {
			jobs.Forget(job)
		}
	}
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		writeJSON(w, http.StatusGone, map[string]any{"ok": false, "error": "operation_expired", "message": "重置卡查询已过期，请重新读取"})
	case errors.Is(err, asyncop.ErrBusy):
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "codex_inventory_busy", "message": "正在查询重置卡，请稍后重试"})
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{"ok": false, "error": "codex_inventory_timeout", "message": "读取重置卡超时"})
	case err != nil:
		writeServiceError(w, err)
	default:
		writeJSON(w, http.StatusOK, struct {
			OK          bool   `json:"ok"`
			OperationID string `json:"operationId,omitempty"`
			*codexresetcredit.ListResult
		}{true, id, result})
	}
}

// RPC and storage errors may include provider output. Retain the machine
// code and HTTP status, but only expose known, static diagnostics in receipts.
func inventoryError(err error) error {
	code, message, status := codexresetcredit.ExtractError(err, "codex_reset_request_failed")
	switch code {
	case "invalid_account_ref", "codex_reset_oauth_required", "codex_account_identity_unavailable",
		"codex_reset_not_supported", "codex_app_server_runtime_home_mismatch", "codex_app_server_account_type_mismatch":
	case "codex_reset_consume_timeout":
		code, message = "codex_inventory_timeout", "读取重置卡超时"
	default:
		message = "无法读取重置卡库存（" + code + "）"
	}
	return &codexresetcredit.CodedError{Code: code, Message: message, StatusCode: status}
}

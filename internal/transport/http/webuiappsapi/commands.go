package webuiappsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

// The launcher has one shared ledger and may restart proxy entries shared by
// several instances. Reject overlapping writes, including from older clients;
// never queue a destructive command behind an action changing its targets.
type deskCommands = asyncop.Group[commandResult]
type deskCommand func(context.Context) commandResult

type commandResult struct {
	status int
	body   map[string]any
}

func (handler *Handler) Close() {
	handler.commands.Close()
	handler.ledger.Clear()
	handler.reads.Close()
}

func (handler *Handler) command(w http.ResponseWriter, r *http.Request, path string) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["async"]) > 1 || (q.Has("async") && q.Get("async") != "1" && q.Get("async") != "0") {
		commandError(w, http.StatusBadRequest, "invalid_operation", "无效的操作参数")
		return
	}
	if r.Method == http.MethodGet {
		if len(q["operationId"]) != 1 || q.Has("async") || q.Get("operationId") == "" {
			commandError(w, http.StatusBadRequest, "invalid_operation", "缺少有效操作编号")
			return
		}
		handler.reply(w, r, handler.commands.LookupScoped(path, q.Get("operationId")), 0)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		commandError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		return
	}
	if q.Has("operationId") {
		commandError(w, http.StatusBadRequest, "invalid_operation", "请使用 GET 查询操作进度")
		return
	}
	// Decode and validate the complete body before admission. A worker owns a
	// typed argument, never an HTTP request, auth headers or response writer.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	deferred := q.Get("async") == "1"
	action := handler.decodeCommand(path, raw, deferred)
	if err != nil || action == nil {
		commandError(w, http.StatusBadRequest, "invalid_payload", "请核对应用、实例选择和操作参数")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	// Reads started before a completed mutation must not be joined by its
	// follow-up GET, even while an older worker is still inside a syscall.
	run := func(ctx context.Context) commandResult {
		defer handler.reads.Clear()
		defer handler.ledger.Clear()
		return action(ctx)
	}
	if !deferred {
		result, err := handler.commands.RunScoped(r.Context(), path, 1, func(ctx context.Context) (commandResult, error) { return run(ctx), nil })
		if err != nil {
			writeCommandError(w, err)
			return
		}
		if result.status == http.StatusOK && (path == DeskKillPath || path == DeskRenewPath) {
			if view, err := handler.quickDeskView(r.Context()); err == nil {
				result.body["desk"] = view
			}
		}
		writeJSON(w, result.status, result.body)
		return
	}
	job, err := handler.commands.StartScoped(path, 2*time.Minute, 1, func(ctx context.Context) (commandResult, error) {
		return run(ctx).receipt(), nil
	})
	if err != nil {
		writeCommandError(w, err)
		return
	}
	handler.reply(w, r, job, 110*time.Millisecond)
}

func (handler *Handler) decodeCommand(path string, raw []byte, deferred bool) deskCommand {
	if len(raw) == 0 && (path == DeskCleanupPath || (!deferred && (path == DeskRenewPath || path == DeskHistoryClearPath))) {
		raw = []byte("{}")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	switch path {
	case LaunchPath:
		var payload launchRequest
		if decoder.Decode(&payload) != nil || (strings.TrimSpace(payload.ID) == "" && strings.TrimSpace(payload.Query) == "") {
			return nil
		}
		return func(ctx context.Context) commandResult { return handler.launch(ctx, payload) }
	case DeskRestartPath:
		var payload struct {
			ID string `json:"id"`
		}
		if decoder.Decode(&payload) != nil || !validInstanceID(strings.TrimSpace(payload.ID)) {
			return nil
		}
		return func(ctx context.Context) commandResult { return handler.restart(ctx, strings.TrimSpace(payload.ID)) }
	case DeskCleanupPath:
		if decoder.Decode(&struct{}{}) != nil {
			return nil
		}
		return handler.cleanup
	}
	var payload struct {
		IDs []string `json:"ids"`
	}
	if decoder.Decode(&payload) != nil {
		return nil
	}
	ids := payload.IDs
	for _, id := range ids {
		if !validInstanceID(strings.TrimSpace(id)) {
			return nil
		}
	}
	switch path {
	case DeskKillPath:
		if len(ids) > 0 {
			return func(ctx context.Context) commandResult { return handler.kill(ctx, ids) }
		}
	case DeskRenewPath:
		if len(ids) > 0 || !deferred {
			return func(ctx context.Context) commandResult { return handler.renew(ctx, ids) }
		}
	case DeskHistoryClearPath:
		// Only legacy synchronous requests may omit the selection. A deferred
		// deletion must never include rows which exited after confirmation.
		if len(ids) > 0 || !deferred {
			return func(ctx context.Context) commandResult { return handler.clearHistory(ctx, ids) }
		}
	}
	return nil
}

func (handler *Handler) reply(w http.ResponseWriter, r *http.Request, job *asyncop.Job[commandResult], wait time.Duration) {
	result, pending, err := handler.commands.Wait(r.Context(), job, wait)
	if pending {
		writeJSON(w, http.StatusAccepted, map[string]any{"pending": true, "kind": "app_desk", "operationId": job.ID(), "retryAfterMs": 35})
		return
	}
	// An inline result has no polling client and must not exhaust the receipt
	// limit when someone removes individual history entries in quick succession.
	if wait > 0 {
		handler.commands.Forget(job)
	}
	if err != nil {
		writeCommandError(w, err)
		return
	}
	body := maps.Clone(result.body)
	if wait == 0 {
		body["operationId"] = job.ID()
	}
	writeJSON(w, result.status, body)
}

func commandError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": code, "message": message})
}

func writeCommandError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, asyncop.ErrBusy):
		commandError(w, http.StatusTooManyRequests, "desk_busy", "看台正在执行其他操作或回执已满，请稍后核对状态")
	case errors.Is(err, asyncop.ErrExpired):
		commandError(w, http.StatusConflict, "operation_expired", "操作回执已失效，请刷新看台核对结果，勿重复提交")
	default:
		commandError(w, http.StatusServiceUnavailable, "operation_incomplete", "无法确认操作结果，请刷新看台核对，勿重复提交")
	}
}

package webuiappsapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

const (
	deskReadTimeout = 2 * time.Second
	deskFreshness   = 3 * time.Second
	// Allow one fast local observation. Leave scheduling and response headroom
	// on both the first request and polls, including time spent authorizing.
	deskInlineWait = 20 * time.Millisecond
)

type deskReads = asyncop.Group[deskReport]

// Published results are immutable. Each poll adds its own operationId to a copy.
type deskReport map[string]any

func (handler *Handler) readReport(ctx context.Context, path, instanceID string) (deskReport, error) {
	if path == DeskPath {
		view, err := handler.deskView(ctx)
		if err != nil {
			return nil, err
		}
		return deskReport{"ok": true, "desk": view}, nil
	}
	rows, err := handler.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if path == DeskAuditPath {
		return auditReport(rows, instanceID), nil
	}
	_, history := appsessions.SplitActive(rows)
	if history == nil {
		history = []appsessions.Instance{}
	}
	history = enrichDeskCLIRoutes(history, handler.aiHomeDir)
	return deskReport{"ok": true, "instances": history}, nil
}

func (handler *Handler) quickDeskView(ctx context.Context) (deskView, error) {
	wait, cancel := context.WithTimeout(ctx, readview.Budget)
	defer cancel()
	return handler.deskView(wait)
}

func (handler *Handler) readDesk(w http.ResponseWriter, r *http.Request, path string, started time.Time) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	id, deferred := q.Get("operationId"), q.Get("async") == "1"
	if err != nil || len(q["async"]) > 1 || (q.Has("async") && !deferred && q.Get("async") != "0") ||
		len(q["operationId"]) > 1 || (q.Has("operationId") && (id == "" || q.Has("async"))) {
		commandError(w, http.StatusBadRequest, "invalid_operation", "看台查询参数无效")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	// Detach values retained by the job from the request URI and its query.
	path = strings.Clone(path)
	code, scope, instanceID := "desk_failed", path, ""
	switch path {
	case DeskHistoryPath:
		code = "history_failed"
	case DeskAuditPath:
		code = "audit_read_failed"
		if q.Has("id") {
			if len(q["id"]) != 1 || !validInstanceID(q.Get("id")) {
				commandError(w, http.StatusBadRequest, "invalid_payload", "id 无效")
				return
			}
			instanceID = strings.Clone(q.Get("id"))
			scope += "?id=" + instanceID
		}
	}
	var report deskReport
	if !deferred && id == "" {
		// A legacy reader cannot distinguish a pending response from zero rows.
		wait, cancel := context.WithDeadline(r.Context(), started.Add(readview.Budget))
		defer cancel()
		report, err = handler.readReport(wait, path, instanceID)
	} else {
		jobs := &handler.reads
		var job *asyncop.Job[deskReport]
		if deferred {
			job, err = jobs.StartReadUntil(scope, deskReadTimeout, 8, started.Add(deskFreshness), func(ctx context.Context) (deskReport, error) {
				return handler.readReport(ctx, path, instanceID)
			})
		} else {
			job = jobs.LookupScoped(scope, id)
		}
		if err == nil {
			var pending bool
			report, pending, err = jobs.Wait(r.Context(), job, deskInlineWait-time.Since(started))
			if r.Context().Err() != nil {
				return
			}
			if pending {
				writeJSON(w, http.StatusAccepted, map[string]any{
					"kind": "app_desk_snapshot", "pending": true, "operationId": job.ID(), "retryAfterMs": 35,
				})
				return
			}
			if deferred {
				jobs.Forget(job)
			}
		}
	}
	if err != nil {
		writeSnapshotError(w, r, code, err)
		return
	}
	if id != "" {
		report = maps.Clone(report)
		report["operationId"] = id
	}
	writeJSON(w, http.StatusOK, report)
}

func writeSnapshotError(w http.ResponseWriter, r *http.Request, code string, err error) {
	if r.Context().Err() != nil {
		return
	}
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		commandError(w, http.StatusGone, "operation_expired", "看台查询已失效，请刷新核实")
	case errors.Is(err, asyncop.ErrBusy):
		commandError(w, http.StatusTooManyRequests, "desk_busy", "正在核实进程状态，请稍后刷新")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		commandError(w, http.StatusServiceUnavailable, code, "进程状态尚未核实，请稍后刷新")
	default:
		commandError(w, http.StatusInternalServerError, code, "读取看台进程记录失败")
	}
}

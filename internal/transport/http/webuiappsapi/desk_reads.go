package webuiappsapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

const deskReadTimeout = 2 * time.Second

type deskReads = asyncop.Group[deskReport]

// Capture only the sanitized result, not request headers or the live ledger.
// A receipt is specific to one endpoint, and never used by a new refresh.
type deskReport struct {
	view    *deskView
	history []appsessions.Instance
	started time.Time
}

func (handler *Handler) readReport(ctx context.Context, path string) (deskReport, error) {
	result := deskReport{started: time.Now()}
	if path == DeskHistoryPath {
		rows, err := handler.snapshot(ctx)
		if err != nil {
			return deskReport{}, err
		}
		_, result.history = appsessions.SplitActive(rows)
		if result.history == nil {
			result.history = []appsessions.Instance{}
		}
		return result, nil
	}
	view, err := handler.deskView(ctx)
	result.view = &view
	return result, err
}

func (handler *Handler) quickDeskView(ctx context.Context) (deskView, error) {
	wait, cancel := context.WithTimeout(ctx, readview.Budget)
	defer cancel()
	return handler.deskView(wait)
}

func (handler *Handler) readDesk(w http.ResponseWriter, r *http.Request, path string) {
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
	code := "desk_failed"
	if path == DeskHistoryPath {
		code = "history_failed"
	}
	var report deskReport
	if !deferred && id == "" {
		// A legacy reader cannot distinguish a pending response from zero rows.
		wait, cancel := context.WithTimeout(r.Context(), readview.Budget)
		defer cancel()
		report, err = handler.readReport(wait, path)
	} else {
		jobs := &handler.reads
		var job *asyncop.Job[deskReport]
		if deferred {
			job, err = jobs.StartRead(path, deskReadTimeout, 8, func(ctx context.Context) (deskReport, error) {
				return handler.readReport(ctx, path)
			})
		} else {
			job = jobs.LookupScoped(path, id)
		}
		if err == nil {
			var pending bool
			report, pending, err = jobs.Wait(r.Context(), job, readview.Budget)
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
			// Even the original caller may not present a delayed receipt as live.
			if err == nil && time.Since(report.started) > 3*time.Second {
				err = asyncop.ErrExpired
			}
		}
	}
	if err != nil {
		writeSnapshotError(w, r, code, err)
		return
	}
	body := map[string]any{"ok": true}
	if id != "" {
		body["operationId"] = id
	}
	if path == DeskHistoryPath {
		body["instances"] = report.history
	} else {
		body["desk"] = report.view
	}
	writeJSON(w, http.StatusOK, body)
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

package webuiprojectsapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// A full session list is a fresh read of one project. Unlike the catalog it
// must not use the 40-row preview or return a truncated discovery as success.
func (handler *Handler) serveProjectSessions(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	path := normalizeProjectPath(q.Get("projectPath"))
	if path == "" {
		writeError(w, http.StatusBadRequest, "missing_projectPath", "缺少项目路径")
		return
	}
	id, deferred := q.Get("operationId"), q.Get("async") == "1"
	if err != nil || len(q["projectPath"]) != 1 || len(q["async"]) > 1 || (q.Has("async") && !deferred && q.Get("async") != "0") ||
		len(q["operationId"]) > 1 || (q.Has("operationId") && (id == "" || q.Has("async"))) {
		writeError(w, http.StatusBadRequest, "invalid_operation", "项目会话查询参数无效")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	scan := func(ctx context.Context) (projectSnapshot, error) {
		return handler.scanSnapshot(ctx, aggregateOptions{projectPath: path, includeAllSessions: true})
	}
	var snapshot projectSnapshot
	var job *asyncop.Job[projectSnapshot]
	jobs := &handler.sessionReads
	ctx := r.Context()
	if deferred || id != "" {
		// The worker owns the scan timeout. Reserve the remainder of the HTTP
		// budget for the live visibility check and encoding the complete list.
		wait, cancel := context.WithTimeout(ctx, 175*time.Millisecond)
		defer cancel()
		ctx = wait
		if deferred {
			job, err = jobs.StartRead(path, handler.scanTimeout, 3, scan)
		} else {
			job = jobs.LookupScoped(path, id)
		}
		if err == nil {
			var pending bool
			snapshot, pending, err = jobs.Wait(ctx, job, 95*time.Millisecond)
			if pending {
				pendingSessions(w, job)
				return
			}
		}
	} else {
		// Legacy readers cannot distinguish a 202 from a missing project.
		legacy, cancel := context.WithTimeout(ctx, handler.scanTimeout)
		defer cancel()
		ctx = legacy
		snapshot, err = scan(ctx)
	}
	if errors.Is(err, asyncop.ErrExpired) {
		writeError(w, http.StatusGone, "operation_expired", "项目会话查询已失效，请刷新后重试")
		return
	}
	if errors.Is(err, asyncop.ErrBusy) {
		writeError(w, http.StatusTooManyRequests, "project_sessions_busy", "正在读取项目会话，请稍后重试")
		return
	}
	// A project may have been hidden, removed or rebound between submission
	// and delivery. Recheck even the first fast reply; a receipt is not a grant.
	current := false
	if err == nil && !snapshot.data.Truncated && len(snapshot.data.Projects) == 1 {
		project := snapshot.data.Projects[0]
		_, shadow := webuiremoteworkspace.ParseShadowProject(handler.aiHomeDir, path)
		if project.Path == path && (!shadow || project.Remote != nil) {
			current, err = handler.snapshotCurrent(ctx, snapshot, path)
		}
		if ctx.Err() != nil && job != nil {
			pendingSessions(w, job)
			return
		}
	}
	if job != nil {
		jobs.Forget(job)
	}
	switch {
	case errors.Is(err, errProjectHidden):
		writeError(w, http.StatusNotFound, "project_not_found", "未找到项目")
	case errors.Is(err, errProjectChanged):
		writeError(w, http.StatusServiceUnavailable, "project_sessions_changed", "项目配置已变化，请刷新后重试")
	case err != nil || snapshot.data.Truncated || ctx.Err() != nil:
		writeError(w, http.StatusServiceUnavailable, "project_sessions_unavailable", "项目会话读取不完整")
	case !current:
		writeError(w, http.StatusNotFound, "project_not_found", "未找到项目")
	default:
		writeJSON(w, http.StatusOK, projectResponse{OK: true, Project: snapshot.data.Projects[0], OperationID: id})
	}
}

func pendingSessions(w http.ResponseWriter, job *asyncop.Job[projectSnapshot]) {
	writeJSON(w, http.StatusAccepted, map[string]any{
		"kind": "project_sessions", "operationId": job.ID(), "pending": true, "retryAfterMs": 45,
	})
}

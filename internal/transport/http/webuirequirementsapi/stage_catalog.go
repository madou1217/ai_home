package webuirequirementsapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

type catalogReads = asyncop.Group[requirements.StageCatalog]

// A cold model/list requires a verified native process. Only the initiating
// reader can follow its result; a new selection always performs fresh checks.
func (h *Handler) stageCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["provider"]) != 1 || len(q["accountRef"]) != 1 || len(q["async"]) > 1 ||
		len(q["operationId"]) > 1 || (q.Has("operationId") && (q.Has("async") || q.Get("operationId") == "")) {
		writeError(w, http.StatusBadRequest, "invalid_operation", "阶段目录参数无效")
		return
	}
	provider, ref := q.Get("provider"), q.Get("accountRef")
	if provider != "codex" || ref == "" || len(ref) > 160 {
		writeServiceError(w, requirements.ErrInvalid)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	load := func(ctx context.Context) (requirements.StageCatalog, error) {
		return h.Service.StageCatalog(ctx, provider, ref)
	}
	var catalog requirements.StageCatalog
	var job *asyncop.Job[requirements.StageCatalog]
	var wait time.Duration
	const limit = 4
	switch {
	case q.Has("operationId"):
		job = h.catalogs.LookupScoped(ref, q.Get("operationId"))
	case q.Get("async") == "1":
		job, err = h.catalogs.StartScoped(ref, 30*time.Second, limit, load)
		if err != nil {
			stageAdmissionError(w, err)
			return
		}
		wait = readview.Budget
	default:
		catalog, err = h.catalogs.RunScoped(r.Context(), ref, limit, load)
	}
	if q.Has("operationId") || wait > 0 {
		var pending bool
		catalog, pending, err = h.catalogs.Wait(r.Context(), job, wait)
		if pending {
			writeJSON(w, http.StatusAccepted, map[string]any{"kind": "requirement_catalog", "pending": true, "operationId": job.ID(), "retryAfterMs": 50})
			return
		}
		if wait > 0 {
			h.catalogs.Forget(job)
		}
	}
	switch {
	case errors.Is(err, asyncop.ErrExpired):
		writeError(w, http.StatusGone, "operation_expired", "原生目录已过期，请刷新账号与模型")
	case errors.Is(err, asyncop.ErrBusy):
		stageAdmissionError(w, err)
	case err != nil:
		writeServiceError(w, err)
	default:
		writeJSON(w, http.StatusOK, struct {
			OK          bool   `json:"ok"`
			OperationID string `json:"operationId,omitempty"`
			requirements.StageCatalog
		}{true, q.Get("operationId"), catalog})
	}
}

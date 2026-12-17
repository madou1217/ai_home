package usagestatsapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/managementops"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

const RunStoragePath = "/v1/management/usage/run-storage"

type RunStorageHandler struct {
	authorizer Authorizer
	home       string
	reads      asyncop.Group[managementops.RunStorage]
}

func NewRunStorageHandler(a Authorizer, home string) *RunStorageHandler {
	return &RunStorageHandler{authorizer: a, home: home}
}

func (h *RunStorageHandler) Close() error {
	h.reads.Close()
	return nil
}

func (h *RunStorageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	w.Header().Set("Cache-Control", "no-store")
	if h.authorizer == nil || !h.authorizer.Authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, 401, map[string]any{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, 405, map[string]any{"error": "method_not_allowed"})
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if q.Has("operationId") && (len(q["operationId"]) != 1 || len(q.Get("operationId")) != 32 || r.Header.Get("Prefer") == "respond-async") {
		writeJSON(w, 400, map[string]any{"error": "invalid_retention_preview"})
		return
	}
	id := q.Get("operationId")
	q.Del("operationId")
	days := 90
	if err != nil || len(q) > 1 || len(q) == 1 && len(q["days"]) != 1 {
		writeJSON(w, 400, map[string]any{"error": "invalid_retention_preview"})
		return
	}
	if q.Has("days") {
		days, err = strconv.Atoi(q.Get("days"))
		if err != nil || days < 1 || days > 3650 || strconv.Itoa(days) != q.Get("days") {
			writeJSON(w, 400, map[string]any{"error": "invalid_retention_preview"})
			return
		}
	}
	load := func(ctx context.Context) (managementops.RunStorage, error) {
		return managementops.InspectRunStorage(ctx, h.home, days, time.Now().UTC())
	}
	// A cold inspection opens the database and walks launch receipts. Prefer
	// lets an older server ignore the opt-in without rejecting the days query.
	const timeout = 5 * time.Second
	var report managementops.RunStorage
	if id == "" && r.Header.Get("Prefer") != "respond-async" {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		report, err = load(ctx)
	} else {
		scope := strconv.Itoa(days)
		var job *asyncop.Job[managementops.RunStorage]
		if id == "" {
			job, err = h.reads.StartReadUntil(scope, timeout, 2, started.Add(15*time.Second), load)
		} else {
			job = h.reads.LookupScoped(scope, id)
		}
		if err == nil {
			var pending bool
			report, pending, err = h.reads.Wait(r.Context(), job, 25*time.Millisecond-time.Since(started))
			if pending {
				writeJSON(w, http.StatusAccepted, map[string]any{
					"kind": "run_storage_preview", "pending": true, "operationId": job.ID(), "retryAfterMs": 40,
				})
				return
			}
			if id == "" {
				h.reads.Forget(job)
			}
		}
	}
	switch {
	case errors.Is(err, asyncop.ErrBusy):
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "run_storage_busy"})
	case errors.Is(err, asyncop.ErrExpired):
		writeJSON(w, http.StatusGone, map[string]any{"error": "run_storage_expired"})
	case err != nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "run_storage_unavailable"})
	default:
		result := map[string]any{"ok": true, "scope": "run_storage_preview", "report": report}
		if id != "" {
			result["operationId"] = id
		}
		writeJSON(w, http.StatusOK, result)
	}
}

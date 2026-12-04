package usagestatsapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/managementops"
)

const RunStoragePath = "/v1/management/usage/run-storage"

type RunStorageHandler struct {
	authorizer Authorizer
	home       string
}

func NewRunStorageHandler(a Authorizer, home string) *RunStorageHandler {
	return &RunStorageHandler{a, home}
}
func (h *RunStorageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	days := 90
	if err != nil || len(q) > 1 {
		writeJSON(w, 400, map[string]any{"error": "invalid_retention_preview"})
		return
	}
	if len(q) == 1 {
		raw := q["days"]
		if len(raw) != 1 {
			writeJSON(w, 400, map[string]any{"error": "invalid_retention_preview"})
			return
		}
		days, err = strconv.Atoi(raw[0])
		if err != nil || days < 1 || days > 3650 || strconv.Itoa(days) != raw[0] {
			writeJSON(w, 400, map[string]any{"error": "invalid_retention_preview"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	report, err := managementops.InspectRunStorage(ctx, h.home, days, time.Now().UTC())
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "run_storage_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "scope": "run_storage_preview", "report": report})
}

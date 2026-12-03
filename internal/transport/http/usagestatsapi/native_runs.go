package usagestatsapi

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"

	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

const NativeRunsPath = "/v1/management/usage/native-runs"

type NativeRunsHandler struct {
	authorizer Authorizer
	home       string
}

func NewNativeRunsHandler(a Authorizer, home string) *NativeRunsHandler {
	return &NativeRunsHandler{a, home}
}
func (h *NativeRunsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	ids := q["run_id"]
	if err != nil || len(q) != 1 || len(ids) != 1 || !usageledger.ValidAgentRunID(ids[0]) {
		writeJSON(w, 400, map[string]any{"error": "invalid_run_id"})
		return
	}
	report, err := nativeagentrun.Lookup(h.home, ids[0])
	if errors.Is(err, fs.ErrNotExist) {
		writeJSON(w, 200, map[string]any{"ok": true, "scope": "native_launch_session_association", "run": nil})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "native_run_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "scope": "native_launch_session_association", "run": report})
}

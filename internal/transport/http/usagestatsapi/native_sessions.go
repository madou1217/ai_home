package usagestatsapi

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

const NativeSessionsPath = "/v1/management/usage/native-sessions"

type NativeSessionsSource interface {
	QueryNativeSessionUsage(context.Context, string, string) ([]usageledger.NativeSessionUsage, error)
}
type NativeSessionsHandler struct {
	authorizer Authorizer
	source     NativeSessionsSource
}

func NewNativeSessionsHandler(a Authorizer, s NativeSessionsSource) (*NativeSessionsHandler, error) {
	if a == nil || s == nil {
		return nil, usageledger.ErrInvalidQuery
	}
	return &NativeSessionsHandler{a, s}, nil
}
func (h *NativeSessionsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorizer.Authorized(r) {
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
	providers, ids := q["provider"], q["session_id"]
	if err != nil || len(q) != 2 || len(providers) != 1 || len(ids) != 1 || !usageledger.ValidNativeSession(providers[0], ids[0]) {
		writeJSON(w, 400, map[string]any{"error": "invalid_native_session"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := h.source.QueryNativeSessionUsage(ctx, providers[0], ids[0])
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "native_session_usage_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "provider": providers[0], "session_id": ids[0], "scope": "native_session_jsonl_observations", "models": rows})
}

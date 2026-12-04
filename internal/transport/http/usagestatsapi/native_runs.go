package usagestatsapi

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

const NativeRunsPath = "/v1/management/usage/native-runs"

type NativeTurnUsageSource interface {
	QueryNativeRunTurnUsage(context.Context, string, string) (usageledger.NativeRunTurnUsage, error)
	QueryNativeRunClaudeUsage(context.Context, string, string) (usageledger.NativeRunTurnUsage, error)
}

type NativeRunsHandler struct {
	turns      NativeTurnUsageSource
	authorizer Authorizer
	home       string
}

func NewNativeRunsHandler(a Authorizer, home string, turns NativeTurnUsageSource) *NativeRunsHandler {
	return &NativeRunsHandler{authorizer: a, home: home, turns: turns}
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
	body := map[string]any{"ok": true, "scope": "native_launch_session_association", "run": report}
	if h.turns != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var usage usageledger.NativeRunTurnUsage
		var err error
		field := "codex_turn_observations"
		if report.Launch.Provider == "claude" {
			field = "claude_prompt_observations"
			usage, err = h.turns.QueryNativeRunClaudeUsage(ctx, report.Launch.RunID, report.Launch.AccountRef)
		} else {
			usage, err = h.turns.QueryNativeRunTurnUsage(ctx, report.Launch.RunID, report.Launch.AccountRef)
		}
		if err != nil {
			writeJSON(w, 503, map[string]any{"error": "native_run_turn_usage_unavailable"})
			return
		}
		body[field] = usage
	}
	writeJSON(w, 200, body)
}

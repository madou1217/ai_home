package usagestatsapi

import (
	"context"
	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const RunHistoryPath = "/v1/management/usage/run-history"

type RunHistorySource interface {
	QueryRecentAgentRuns(context.Context) (usageledger.RunHistory, error)
	QueryAgentRunHistoryPage(context.Context, int64) (usageledger.RunHistory, error)
}
type RunHistoryHandler struct {
	authorizer Authorizer
	source     RunHistorySource
	home       string
}

func NewRunHistoryHandler(a Authorizer, s RunHistorySource, home string) *RunHistoryHandler {
	return &RunHistoryHandler{a, s, home}
}
func (h *RunHistoryHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	source := q["source"]
	if err != nil || len(source) != 1 || (source[0] != "gateway" && source[0] != "native") {
		writeJSON(w, 400, map[string]any{"error": "invalid_run_history_source"})
		return
	}
	var before int64
	cursor, hasCursor := q["cursor"]
	if hasCursor && len(cursor) == 1 && source[0] == "gateway" {
		before, err = strconv.ParseInt(cursor[0], 10, 64)
		if err != nil || before <= 0 || strconv.FormatInt(before, 10) != cursor[0] {
			writeJSON(w, 400, map[string]any{"error": "invalid_run_history_cursor"})
			return
		}
	}
	if (!hasCursor && len(q) != 1) || (hasCursor && (len(q) != 2 || before <= 0)) {
		writeJSON(w, 400, map[string]any{"error": "invalid_run_history_source"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var out usageledger.RunHistory
	if source[0] == "native" {
		out, err = nativeagentrun.Recent(ctx, h.home)
	} else if h.source != nil {
		out, err = h.source.QueryAgentRunHistoryPage(ctx, before)
	} else {
		err = usageledger.ErrInvalidQuery
	}
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "run_history_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "scope": "bounded_run_discovery", "source": source[0], "history": out})
}

package usagestatsapi

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

const AgentRunsPath = "/v1/management/usage/agent-runs"

type AgentRunsSource interface {
	QueryAgentRunUsage(context.Context, string) ([]usageledger.AgentRunStats, error)
}
type GatewayToolSource interface {
	QueryGatewayToolUsage(context.Context, string) ([]usageledger.GatewayToolUsage, error)
}

type AgentRunsHandler struct {
	authorizer Authorizer
	source     AgentRunsSource
}

func NewAgentRunsHandler(a Authorizer, s AgentRunsSource) (*AgentRunsHandler, error) {
	if a == nil || s == nil {
		return nil, usageledger.ErrInvalidQuery
	}
	return &AgentRunsHandler{a, s}, nil
}
func (h *AgentRunsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	query, err := url.ParseQuery(r.URL.RawQuery)
	ids := query["run_id"]
	if err != nil || len(query) != 1 || len(ids) != 1 || !usageledger.ValidAgentRunID(ids[0]) {
		writeJSON(w, 400, map[string]any{"error": "invalid_run_id"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := h.source.QueryAgentRunUsage(ctx, ids[0])
	if err != nil {
		writeJSON(w, 503, map[string]any{"error": "agent_usage_unavailable"})
		return
	}
	body := map[string]any{"ok": true, "runs": rows, "scope": "recorded_successful_usage_facts"}
	if source, ok := h.source.(GatewayToolSource); ok {
		tools, err := source.QueryGatewayToolUsage(ctx, ids[0])
		if err != nil {
			writeJSON(w, 503, map[string]any{"error": "agent_tool_usage_unavailable"})
			return
		}
		body["tool_observations"] = tools
		body["tool_scope"] = "canonical_gateway_tool_evidence"
	}
	writeJSON(w, 200, body)
}

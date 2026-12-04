package usagestatsapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/madou1217/ai_home/core/usageledger"
)

type gatewayToolQueryFixture struct {
	toolErr error
	queried int
}

func (f *gatewayToolQueryFixture) QueryAgentRunUsage(context.Context, string) ([]usageledger.AgentRunStats, error) {
	return []usageledger.AgentRunStats{}, nil
}
func (f *gatewayToolQueryFixture) QueryGatewayToolUsage(_ context.Context, id string) ([]usageledger.GatewayToolUsage, error) {
	f.queried++
	return []usageledger.GatewayToolUsage{{ClientScope: usageledger.NewAgentRun(id, "client").Scope, Observed: 1, ReportedFailure: 1}}, f.toolErr
}
func TestGatewayToolsManagementResponse(t *testing.T) {
	id := "ar_0123456789abcdef0123456789abcdef"
	f := &gatewayToolQueryFixture{}
	h, err := NewAgentRunsHandler(testAuthorizer(true), f)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, AgentRunsPath+"?run_id="+id, nil))
	var body struct {
		Scope     string                         `json:"scope"`
		ToolScope string                         `json:"tool_scope"`
		Runs      []usageledger.AgentRunStats    `json:"runs"`
		Tools     []usageledger.GatewayToolUsage `json:"tool_observations"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 200 || body.Scope != "recorded_successful_usage_facts" || body.ToolScope != "canonical_gateway_tool_evidence" || len(body.Runs) != 0 || len(body.Tools) != 1 || body.Tools[0].ReportedFailure != 1 {
		t.Fatalf("response=%s status=%d error=%v", w.Body.String(), w.Code, err)
	}
	for _, tc := range []struct {
		auth          bool
		method, query string
		code          int
	}{{false, "GET", "?run_id=" + id, 401}, {true, "POST", "?run_id=" + id, 405}, {true, "GET", "?run_id=bad", 400}} {
		before := f.queried
		h, _ := NewAgentRunsHandler(testAuthorizer(tc.auth), f)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, AgentRunsPath+tc.query, nil))
		if w.Code != tc.code || f.queried != before {
			t.Fatalf("invalid access status=%d query count=%d", w.Code, f.queried)
		}
	}
	f.toolErr = errors.New("unavailable")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, AgentRunsPath+"?run_id="+id, nil))
	if w.Code != 503 {
		t.Fatalf("expected explicit storage error: %d", w.Code)
	}
}

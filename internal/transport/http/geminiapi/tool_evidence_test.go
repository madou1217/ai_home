package geminiapi

import (
	"context"
	"testing"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/adapters/clientprotocol/gemini"
)

type evidenceExecutor func(context.Context, inference.Request, inferencegateway.EventSink) error

func (f evidenceExecutor) Execute(ctx context.Context, r inference.Request, emit inferencegateway.EventSink) error {
	return f(ctx, r, emit)
}

type evidenceSink struct {
	events []usageledger.GatewayToolEvent
}

func (s *evidenceSink) RecordGatewayToolEvents(_ context.Context, events []usageledger.GatewayToolEvent) error {
	s.events = append(s.events, events...)
	return nil
}
func TestGeminiExplicitToolEvidence(t *testing.T) {
	run := usageledger.NewAgentRun("ar_0123456789abcdef0123456789abcdef", "client")
	ctx := inferencegateway.WithAgentRun(context.Background(), run)
	adapter, err := gemini.NewAdapter(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"contents":[
 {"role":"user","parts":[{"text":"test"}]},
 {"role":"model","parts":[{"functionCall":{"name":"fallback","args":{}}}]},
 {"role":"user","parts":[{"functionResponse":{"name":"fallback","response":{"error":"not an explicit failure"}}}]},
 {"role":"model","parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{}}},{"functionCall":{"id":"call_b","name":"lookup","args":{}}}]},
 {"role":"model","parts":[{"functionResponse":{"id":"call_a","name":"lookup","response":{"value":1}}},{"functionResponse":{"id":"call_b","name":"lookup","response":{"error":"body is not evidence"}}}]}
 ]}`)
	exchange, err := adapter.BindWithModel("test-model", body, true)
	if err != nil {
		t.Fatal(err)
	}
	req := exchange.CanonicalRequest()
	obs := &evidenceSink{}
	completed, err := inference.NewNamespacedToolCallCompletedEvent(0, 0, 0, "call_new", "tools", "lookup", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	base := evidenceExecutor(func(_ context.Context, _ inference.Request, emit inferencegateway.EventSink) error {
		return emit(completed)
	})
	wrapped := inferencegateway.ObserveGatewayTools(base, obs)
	if err = wrapped.Execute(withExplicitToolResults(ctx, body), req, func(inference.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	identity, _ := inference.NewToolIdentity("lookup")
	expected := map[usageledger.GatewayToolEvent]bool{}
	for _, id := range []string{"call_a", "call_b"} {
		e, ok := usageledger.NewGatewayToolEvent(run, inference.ClientProtocolGeminiGenerateContent, id, identity, usageledger.GatewayToolReturned)
		if !ok {
			t.Fatal("expected result")
		}
		expected[e] = true
	}
	issue, ok := usageledger.NewGatewayToolEvent(run, inference.ClientProtocolGeminiGenerateContent, "call_new", identity, usageledger.GatewayToolIssued)
	if !ok {
		t.Fatal("expected issue")
	}
	expected[issue] = true
	if len(obs.events) != 3 {
		t.Fatalf("events=%+v", obs.events)
	}
	for _, e := range obs.events {
		if !expected[e] {
			t.Fatalf("unexpected event %+v", e)
		}
		delete(expected, e)
	}
	if len(expected) != 0 {
		t.Fatalf("missing events %+v", expected)
	}
	obs.events = nil
	if err = wrapped.Execute(ctx, req, func(inference.StreamEvent) error { return nil }); err != nil || len(obs.events) != 1 || obs.events[0] != issue {
		t.Fatalf("canonical fallback must not supply results: %+v %v", obs.events, err)
	}
	obs.events = nil
	if err = wrapped.Execute(withExplicitToolResults(context.Background(), body), req, func(inference.StreamEvent) error { return nil }); err != nil || len(obs.events) != 0 {
		t.Fatalf("unscoped: %+v %v", obs.events, err)
	}
}

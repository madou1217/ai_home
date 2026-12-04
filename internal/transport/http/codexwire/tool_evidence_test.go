package codexwire

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
)

type testToolSink struct {
	events []usageledger.GatewayToolEvent
	calls  int
}

func (s *testToolSink) RecordGatewayToolEvents(ctx context.Context, events []usageledger.GatewayToolEvent) error {
	if _, ok := ctx.Deadline(); !ok {
		panic("missing deadline")
	}
	s.calls++
	s.events = append(s.events, events...)
	return errors.New("test observer unavailable")
}
func TestToolEvidenceProtocolBoundary(t *testing.T) {
	run := usageledger.NewAgentRun("ar_0123456789abcdef0123456789abcdef", "client")
	ctx := inferencegateway.WithAgentRun(context.Background(), run)
	s := &testToolSink{}
	e := NewToolEvidence(ctx, s)
	e.ObserveRequest([]byte(`{"generate":false,"input":[{"type":"function_call_output","call_id":"warmup"}]}`))
	e.ObserveRequest([]byte(`{"input":[{"type":"function_call","name":"history","call_id":"old"},{"type":"function_call_output","call_id":"f","output":"private"},{"type":"custom_tool_call_output","call_id":"c","output":"private"},{"type":"function_call_output","call_id":"f"},{"type":"local_shell_call_output","call_id":"ignored"}]}`))
	e.Flush(ctx)
	if len(s.events) != 2 || s.calls != 1 {
		t.Fatalf("input evidence=%+v", s.events)
	}
	for _, v := range s.events {
		if v.Phase != usageledger.GatewayToolReturned || v.IdentityDigest != "" || v.Run != run {
			t.Fatalf("unexpected result: %+v", v)
		}
	}
	s.events = nil
	for _, frame := range []string{
		`{"type":"response.output_item.added","item":{"type":"function_call","name":"lookup","call_id":"added"}}`,
		`{"type":"response.function_call_arguments.done","call_id":"delta","arguments":"secret"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","name":"lookup","call_id":"f","status":"completed","arguments":"secret"}}`,
		`{"type":"response.output_item.done","item":{"type":"custom_tool_call","name":"edit","call_id":"c","input":"secret"}}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","name":"lookup","call_id":"unfinished","status":"incomplete"}}`,
		`{"type":"response.failed","response":{"output":[{"type":"function_call","name":"lookup","call_id":"failed"}]}}`,
		`{"type":"response.completed","response":{"output":[{"type":"function_call","name":"lookup","call_id":"f","status":"completed"},{"type":"custom_tool_call","name":"edit","call_id":"c"},{"type":"web_search_call","name":"search","call_id":"server"}]}}`,
	} {
		e.ObserveEvent([]byte(frame))
	}
	e.ObserveResponse([]byte(`{"status":"completed","output":[{"type":"function_call","name":"lookup","call_id":"f"},{"type":"function_call","namespace":"tools","name":"lookup","call_id":"json"}]}`))
	e.ObserveResponse([]byte(`{"status":"incomplete","output":[{"type":"function_call","name":"lookup","call_id":"bad"}]}`))
	e.Flush(ctx)
	if len(s.events) != 3 || s.calls != 2 {
		t.Fatalf("output evidence=%+v calls=%d", s.events, s.calls)
	}
	expected, _ := usageledger.NewGatewayToolEvent(run, inference.ClientProtocolOpenAIResponses, "f", mustToolIdentity(t, "lookup"), usageledger.GatewayToolIssued)
	if s.events[0] != expected {
		t.Fatalf("wire and canonical identity differ: %+v", s.events[0])
	}
	for _, v := range s.events {
		if v.Phase != usageledger.GatewayToolIssued || !v.IsValid() {
			t.Fatalf("invalid issue: %+v", v)
		}
	}
	e.Flush(ctx)
	if s.calls != 2 {
		t.Fatal("empty flush")
	}
	nilEvidence := NewToolEvidence(context.Background(), s)
	nilEvidence.ObserveRequest([]byte(`{"input":[]}`))
	nilEvidence.ObserveEvent(nil)
	nilEvidence.Flush(ctx)
	if s.calls != 2 {
		t.Fatal("unscoped record")
	}
}
func mustToolIdentity(t *testing.T, name string) inference.ToolIdentity {
	t.Helper()
	i, err := inference.NewToolIdentity(name)
	if err != nil {
		t.Fatal(err)
	}
	return i
}
func TestToolEvidenceBoundedBatch(t *testing.T) {
	ctx := inferencegateway.WithAgentRun(context.Background(), usageledger.NewAgentRun("ar_0123456789abcdef0123456789abcdef", "client"))
	s := &testToolSink{}
	e := NewToolEvidence(ctx, s)
	for i := 0; i < 300; i++ {
		e.ObserveEvent([]byte(fmt.Sprintf(`{"type":"response.output_item.done","item":{"type":"function_call","name":"lookup","call_id":"call_%d"}}`, i)))
	}
	e.Flush(ctx)
	if len(s.events) != toolEvidenceLimit {
		t.Fatalf("events=%d", len(s.events))
	}
	e.ObserveEvent([]byte(`{"type":"response.output_item.done","item":{"type":"function_call","name":"lookup","call_id":"next"}}`))
	e.Flush(ctx)
	if len(s.events) != toolEvidenceLimit+1 {
		t.Fatal("next turn did not reset budget")
	}
}

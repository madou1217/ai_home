package inferencegateway

import (
	"context"
	"errors"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
	"testing"
)

type toolTestExecutor func(context.Context, inference.Request, EventSink) error

func (f toolTestExecutor) Execute(c context.Context, r inference.Request, e EventSink) error {
	return f(c, r, e)
}

type toolTestObserver struct {
	events []usageledger.GatewayToolEvent
	err    error
}

func (o *toolTestObserver) RecordGatewayToolEvents(_ context.Context, e []usageledger.GatewayToolEvent) error {
	o.events = append(o.events, e...)
	return o.err
}
func TestObserveGatewayToolsEvidenceBoundary(t *testing.T) {
	run := usageledger.NewAgentRun("ar_0123456789abcdef0123456789abcdef", "client")
	ctx := WithAgentRun(context.Background(), run)
	text, _ := inference.NewTextContent("private user input")
	user, _ := inference.NewMessage(inference.RoleUser, text)
	old, _ := inference.NewToolCallContent("history", "lookup", []byte(`{"private":"argument"}`))
	assistant, _ := inference.NewMessage(inference.RoleAssistant, old)
	result, _ := inference.NewToolResultContent("history", true, text)
	reply, _ := inference.NewMessage(inference.RoleUser, result)
	req, err := inference.NewRequest(inference.RequestInput{ClientProtocol: inference.ClientProtocolAnthropicMessages, Model: "test-model", Messages: []inference.Message{user, assistant, reply}})
	if err != nil {
		t.Fatal(err)
	}
	call, _ := inference.NewToolCallCompletedEvent(1, 0, 0, "new_call", "lookup", []byte(`{"private":"argument"}`))
	started, _ := inference.NewToolCallStartedEvent(0, 0, 0, "new_call", "lookup")
	obs := &toolTestObserver{err: errors.New("storage down")}
	stop := errors.New("transport failure")
	base := toolTestExecutor(func(_ context.Context, _ inference.Request, emit EventSink) error {
		if err := emit(started); err != nil {
			return err
		}
		if err := emit(call); err != nil {
			return err
		}
		return emit(call)
	})
	wrapped := ObserveGatewayTools(base, obs)
	n := 0
	err = wrapped.Execute(ctx, req, func(inference.StreamEvent) error {
		n++
		if n == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || n != 3 || len(obs.events) != 2 {
		t.Fatalf("err=%v n=%d observations=%+v", err, n, obs.events)
	}
	if obs.events[0].Phase != usageledger.GatewayToolReportedFailure || obs.events[1].Phase != usageledger.GatewayToolIssued || obs.events[0].CallDigest == obs.events[1].CallDigest {
		t.Fatalf("wrong observations: %+v", obs.events)
	}
	obs.events = nil
	if err = wrapped.Execute(context.Background(), req, func(inference.StreamEvent) error { return nil }); err != nil || len(obs.events) != 0 {
		t.Fatalf("unscoped recording: %v %+v", err, obs.events)
	}
}

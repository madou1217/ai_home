package codexresponseshttp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/transport/http/codexwire"
)

type toolEvidenceSink struct {
	events []usageledger.GatewayToolEvent
}

func (s *toolEvidenceSink) RecordGatewayToolEvents(_ context.Context, events []usageledger.GatewayToolEvent) error {
	s.events = append(s.events, events...)
	return nil
}
func TestNativeHTTPStreamToolEvidence(t *testing.T) {
	ctx := inferencegateway.WithAgentRun(context.Background(), usageledger.NewAgentRun("ar_0123456789abcdef0123456789abcdef", "client"))
	sink := &toolEvidenceSink{}
	handler := &Handler{Dependencies: Dependencies{Clock: time.Now, ToolObserver: sink}}
	e := codexwire.NewToolEvidence(ctx, sink)
	raw := "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"lookup\"}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"lookup\"}]}}\n\n"
	out := handler.observeStream(strings.NewReader(raw), http.Header{}, "acct_0123456789abcdef0123", e)
	e.Flush(ctx)
	if !out.completed || len(sink.events) != 1 || sink.events[0].Phase != usageledger.GatewayToolIssued {
		t.Fatalf("out=%+v events=%+v", out, sink.events)
	}
}

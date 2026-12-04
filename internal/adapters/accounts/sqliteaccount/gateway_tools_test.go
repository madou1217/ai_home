package sqliteaccount

import (
	"context"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
	"testing"
)

func TestGatewayToolEvidenceReplayAndIsolation(t *testing.T) {
	ctx := context.Background()
	s, _ := openUsageDocumentStore(t)
	id := "ar_0123456789abcdef0123456789abcdef"
	a := usageledger.NewAgentRun(id, "client-a")
	b := usageledger.NewAgentRun(id, "client-b")
	p := inference.ClientProtocolAnthropicMessages
	identity, _ := inference.NewToolIdentity("lookup")
	other, _ := inference.NewToolIdentity("different")
	event := func(r usageledger.AgentRun, p inference.ClientProtocolID, c string, i inference.ToolIdentity, phase int) usageledger.GatewayToolEvent {
		t.Helper()
		e, ok := usageledger.NewGatewayToolEvent(r, p, c, i, phase)
		if !ok {
			t.Fatal("invalid event")
		}
		return e
	}
	put := func(es ...usageledger.GatewayToolEvent) {
		t.Helper()
		if err := s.RecordGatewayToolEvents(ctx, es); err != nil {
			t.Fatal(err)
		}
	}
	put(event(a, p, "orphan", inference.ToolIdentity{}, 2))
	for _, c := range []string{"waiting", "returned", "failed", "conflict", "identity"} {
		e := event(a, p, c, identity, 1)
		put(e, e)
	}
	for _, c := range []string{"returned", "conflict"} {
		e := event(a, p, c, inference.ToolIdentity{}, 2)
		put(e, e)
	}
	for _, c := range []string{"failed", "conflict"} {
		e := event(a, p, c, inference.ToolIdentity{}, 4)
		put(e, e)
	}
	put(event(a, p, "identity", other, 1))
	put(event(b, p, "returned", identity, 1))
	put(event(a, inference.ClientProtocolOpenAIResponses, "returned", identity, 1))
	// A result from another scope or protocol cannot complete the observed call.
	put(event(b, p, "waiting", inference.ToolIdentity{}, 2))
	put(event(a, inference.ClientProtocolOpenAIChatCompletions, "waiting", inference.ToolIdentity{}, 2))
	rows, err := s.QueryGatewayToolUsage(ctx, id)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	expected := map[string]usageledger.GatewayToolUsage{
		a.Scope: {ClientScope: a.Scope, Observed: 6, AwaitingResult: 2, Returned: 1, ReportedFailure: 1, Conflicted: 2},
		b.Scope: {ClientScope: b.Scope, Observed: 1, AwaitingResult: 1},
	}
	for _, r := range rows {
		if r != expected[r.ClientScope] {
			t.Fatalf("unexpected %+v", r)
		}
	}
	var n int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM usage_ledger").Scan(&n); err != nil || n != 0 {
		t.Fatalf("tool observations changed billing: %d %v", n, err)
	}
	if err = s.RecordGatewayToolEvents(ctx, []usageledger.GatewayToolEvent{{Run: a}}); err == nil {
		t.Fatal("accepted invalid event")
	}
}

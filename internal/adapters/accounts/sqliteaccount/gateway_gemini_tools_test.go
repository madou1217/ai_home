package sqliteaccount

import (
	"context"
	"testing"

	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/core/usageledger"
)

func TestGatewayGeminiToolEvidenceUpgrade(t *testing.T) {
	ctx := context.Background()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatal(err)
	}
	opts := OpenOptions{AIHomeDir: t.TempDir(), Catalog: catalog}
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	id := "ar_0123456789abcdef0123456789abcdef"
	a := usageledger.NewAgentRun(id, "client-a")
	b := usageledger.NewAgentRun(id, "client-b")
	name, _ := inference.NewToolIdentity("lookup")
	wrong, _ := inference.NewToolIdentity("other")
	p := inference.ClientProtocolGeminiGenerateContent
	ev := func(run usageledger.AgentRun, p inference.ClientProtocolID, id string, i inference.ToolIdentity, phase int) usageledger.GatewayToolEvent {
		t.Helper()
		e, ok := usageledger.NewGatewayToolEvent(run, p, id, i, phase)
		if !ok {
			t.Fatal("invalid event")
		}
		return e
	}
	old := ev(a, inference.ClientProtocolOpenAIResponses, "same_id", name, 1)
	if err = s.RecordGatewayToolEvents(ctx, []usageledger.GatewayToolEvent{old}); err != nil {
		t.Fatal(err)
	}
	// Simulate the immediately preceding schema without the additive Gemini table.
	if _, err = s.db.ExecContext(ctx, "DROP TABLE gateway_gemini_tool_events"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.QueryGatewayToolUsage(ctx, id)
	if err != nil || len(rows) != 1 || rows[0].Observed != 1 || rows[0].AwaitingResult != 1 {
		t.Fatalf("old evidence lost: %+v %v", rows, err)
	}
	put := func(es ...usageledger.GatewayToolEvent) {
		t.Helper()
		if err := s.RecordGatewayToolEvents(ctx, es); err != nil {
			t.Fatal(err)
		}
	}
	for _, call := range []string{"same_id", "second", "wrong_name"} {
		e := ev(a, p, call, name, 1)
		put(e, e)
	}
	e := ev(a, p, "same_id", name, 2)
	put(e, e)
	put(ev(a, p, "wrong_name", wrong, 2))
	put(ev(a, p, "wrong_name", name, 2))
	put(ev(b, p, "second", name, 2), ev(a, p, "orphan", name, 2))
	put(ev(b, p, "same_id", name, 1))
	rows, err = s.QueryGatewayToolUsage(ctx, id)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%+v %v", rows, err)
	}
	expected := map[string]usageledger.GatewayToolUsage{
		a.Scope: {ClientScope: a.Scope, Observed: 4, AwaitingResult: 2, Returned: 1, Conflicted: 1},
		b.Scope: {ClientScope: b.Scope, Observed: 1, AwaitingResult: 1},
	}
	for _, r := range rows {
		if r != expected[r.ClientScope] {
			t.Fatalf("unexpected %+v", r)
		}
	}
	if _, ok := usageledger.NewGatewayToolEvent(a, p, "second", name, 4); ok {
		t.Fatal("Gemini cannot infer execution failure")
	}
}

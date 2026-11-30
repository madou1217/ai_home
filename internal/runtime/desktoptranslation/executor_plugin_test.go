package desktoptranslation

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/translation"
)

type testPluginSource struct {
	snapshot           translation.PluginSnapshot
	acquired, released int
}

func (s *testPluginSource) AcquireTranslationProviders(context.Context) translation.PluginSnapshot {
	s.acquired++
	snap := s.snapshot
	snap.Release = func() { s.released++ }
	return snap
}

func TestDesktopPluginUsesSharedCache(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "app-state.db")
	d, _ := translation.FindProviderDescriptor("deepl")
	d.ID = "plugin-test"
	d.ConfigOwner = "test-owner"
	if _, err := translation.WriteProviderConfig(ctx, db, d, map[string]any{"apiKey": "fixture"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	source := &testPluginSource{snapshot: translation.PluginSnapshot{Providers: map[string]translation.PluginProvider{d.ID: {Descriptor: d, Revision: "fixture-v1", Execute: func(_ context.Context, _ translation.ExecuteRouteInput, cfg map[string]string, _ func(translation.StreamEvent)) translation.RunResult {
		calls++
		if cfg["apiKey"] != "fixture" {
			t.Error("missing provider config")
		}
		return translation.RunResult{OK: true, Text: "共享译文"}
	}}}}}
	gateway := translation.GatewayConfig{ClientKey: func() string { return "fixture-master" }}
	routes := []translation.Route{{ID: "plugin-route", Provider: d.ID, Model: "default", Enabled: true, Operations: []string{"selection"}}}
	exec := &Executor{DatabasePath: db, Gateway: gateway, Plugins: source}
	request := TranslationRequest{Text: "Hello", Source: "en", Target: "zh-Hans", Routes: routes, ExecutionTarget: "direct-provider"}
	result := exec.Execute(ctx, request, nil)
	if !result.OK || result.Cached || calls != 1 {
		t.Fatalf("desktop initial result: %+v calls=%d", result, calls)
	}
	snap := source.AcquireTranslationProviders(ctx)
	prompt := translation.BuildTranslationMessages(translation.TranslationMessagesInput{Text: request.Text, Source: request.Source, Target: request.Target})
	result = translation.RunCachedRoutes(ctx, translation.ExecuteRouteInput{Text: request.Text, Source: request.Source, Target: request.Target, Operation: "selection", Messages: prompt.Messages}, translation.RunOptions{DatabasePath: db, Gateway: gateway, Plugins: snap, Routes: routes, Operation: "selection"}, translation.CachePolicy{Enabled: true, Days: 7, Scope: translation.GatewayCacheScope(gateway)}, nil)
	snap.Close()
	if !result.OK || !result.Cached || calls != 1 {
		t.Fatalf("server cache miss: %+v calls=%d", result, calls)
	}
	if source.acquired != 2 || source.released != 2 {
		t.Fatalf("plugin leases: acquired=%d released=%d", source.acquired, source.released)
	}
}

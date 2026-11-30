package translation

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheConfigSnapshotPinsExecution(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app-state.db")
	d, _ := FindProviderDescriptor("deepl")
	if _, e := WriteProviderConfig(ctx, path, d, map[string]any{"apiKey": "old"}, time.Now()); e != nil {
		t.Fatal(e)
	}
	var used string
	d.ID = "plugin-deepl"
	d.ConfigOwner = "test.owner"
	if _, e := WriteProviderConfig(ctx, path, d, map[string]any{"apiKey": "old"}, time.Now()); e != nil {
		t.Fatal(e)
	}
	opts := RunOptions{DatabasePath: path, Operation: "selection", Routes: []Route{{ID: "r", Provider: d.ID, Enabled: true, Operations: []string{"selection"}}}, Plugins: PluginSnapshot{Providers: map[string]PluginProvider{d.ID: {Descriptor: d, Revision: "v1", Execute: func(_ context.Context, _ ExecuteRouteInput, cfg map[string]string, _ func(StreamEvent)) RunResult {
		used = cfg["apiKey"]
		cfg["apiKey"] = "mutated"
		return RunResult{OK: true, Text: "ok"}
	}}}}}
	plan := PlanRoutes(opts.Routes, opts.Operation, opts.Plugins)
	opts = opts.pinProviderConfigs(ctx, plan)
	input := ExecuteRouteInput{Text: "hello", Source: "en", Target: "zh-Hans"}
	policy := CachePolicy{Enabled: true, Scope: "scope", Days: 7}
	key := translationCacheKey(ctx, input, opts, policy, plan)
	if key == "" {
		t.Fatal("empty key")
	}
	if _, e := WriteProviderConfig(ctx, path, d, map[string]any{"apiKey": "new"}, time.Now()); e != nil {
		t.Fatal(e)
	}
	result := RunRoutes(ctx, input, opts, nil)
	if !result.OK || used != "old" {
		t.Fatalf("execution did not use pinned config: %s %+v", used, result.Error)
	}
	if got := translationCacheKey(ctx, input, opts, policy, plan); got != key {
		t.Fatal("snapshot mutated during execution")
	}
	if got := translationCacheKey(ctx, input, opts.pinProviderConfigs(ctx, plan), policy, plan); got == key {
		t.Fatal("new config did not change key")
	}
}

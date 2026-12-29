package aihserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/managementops"
	"github.com/madou1217/ai_home/internal/runtime/usagedaemons"
)

func TestHostUsageScanPortScansAllLocalProvidersInBackground(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	aiHome := t.TempDir()

	chatDir := filepath.Join(hostHome, ".gemini", "tmp", "proj", "chats")
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	jsonl := "{\"sessionId\":\"bg-gem-1\",\"startTime\":\"2026-12-28T10:00:00Z\"}" + "\n" +
		"{\"id\":\"g1\",\"timestamp\":\"2026-12-28T10:00:01Z\",\"type\":\"gemini\",\"model\":\"gemini-3.8-flash\",\"tokens\":{\"input\":100,\"output\":10,\"cached\":0,\"thoughts\":0,\"total\":110}}" + "\n"
	if err := os.WriteFile(filepath.Join(chatDir, "session-bg.jsonl"), []byte(jsonl), 0o600); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}

	store, err := managementops.NewUsageStore(ctx, filepath.Join(t.TempDir(), "aih.db"), []string{"gemini", "kimi"}, time.Now)
	if err != nil {
		t.Fatalf("NewUsageStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	cat, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("NewCatalog: %v", err)
	}
	port := &hostUsageScanPort{
		aiHomeDir:   aiHome,
		hostHomeDir: hostHome,
		usageStore:  store,
		catalog:     cat,
		now:         time.Now,
	}
	res, err := port.ScanUsage(ctx, usagedaemons.UsageScanRequest{})
	if err != nil {
		t.Fatalf("ScanUsage() error = %v", err)
	}
	ns, ok := res.Summary["nativeSessions"].(map[string]any)
	if !ok || len(ns) == 0 {
		t.Fatalf("nativeSessions summary missing: %+v", res.Summary)
	}
	gem, ok := ns["gemini"].(map[string]any)
	if !ok || gem["status"] != "ok" {
		t.Fatalf("gemini not scanned in background port: %+v", ns["gemini"])
	}
	kim, ok := ns["kimi"].(map[string]any)
	if !ok || kim["status"] == "unavailable" {
		t.Fatalf("kimi wrongly unavailable in background port: %+v", ns["kimi"])
	}
	var n int
	_ = store.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM model_usage_records WHERE provider='gemini' AND session_id='bg-gem-1'").Scan(&n)
	if n != 1 {
		t.Fatalf("gemini background row count = %d, want 1", n)
	}
}

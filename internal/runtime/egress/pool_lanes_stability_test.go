package egress

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
	"github.com/madou1217/ai_home/internal/runtime/egresssource"
)

func writeStabilityPoolNodes(t *testing.T, home string, mutate func([]map[string]any) []map[string]any) {
	t.Helper()
	nodes := []map[string]any{
		{"id": "n1", "name": "node-1", "protocol": "trojan", "server": "us1.example.com", "port": 443, "password": "pw", "countryCode": "US"},
		{"id": "n2", "name": "node-2", "protocol": "trojan", "server": "us2.example.com", "port": 443, "password": "pw", "countryCode": "US"},
	}
	if mutate != nil {
		nodes = mutate(nodes)
	}
	doc := map[string]any{
		"version": 1, "updatedAt": time.Now().UnixMilli(),
		"subscriptions": []any{},
		"nodes":         nodes,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "proxy-pool.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPoolLanesCurrentIgnoresMetadataOnlyMtimeChurn(t *testing.T) {
	home := t.TempDir()
	writeStabilityPoolNodes(t, home, nil)
	fp := PoolFingerprint(home)
	if fp == "" {
		t.Fatal("expected non-empty PoolFingerprint")
	}
	rev := egresssource.Read(home).String()
	state := &PoolStateFile{
		EngineFingerprint: fp,
		SourceRevision:    rev,
		Lanes:             map[string]string{"acct_1": "http://127.0.0.1:56798"},
		ProxyURL:          "http://127.0.0.1:17890",
	}

	// Simulate MeasureLatency writing latencyMs/latencyAt/lastChecked (excluded from
	// engineFingerprint) which still bumps proxy-pool.json mtime -> SourceRevision.
	time.Sleep(5 * time.Millisecond)
	writeStabilityPoolNodes(t, home, func(nodes []map[string]any) []map[string]any {
		for _, n := range nodes {
			n["latencyMs"] = 321
			n["latencyAt"] = time.Now().UnixMilli()
			n["lastChecked"] = time.Now().UnixMilli()
		}
		return nodes
	})
	if egresssource.Read(home).String() == rev {
		t.Fatal("expected SourceRevision (mtime) to change after rewrite")
	}
	if !poolLanesCurrent(home, state) {
		t.Fatal("metadata-only latency write must not invalidate live pool lanes")
	}
	lane, err := poolLaneFromState(state, home, "acct_1", false, os.Getpid(), nil, 0)
	if err != nil || lane != "http://127.0.0.1:56798" {
		t.Fatalf("expected lane to resolve during metadata churn, got lane=%q err=%v", lane, err)
	}

	// A real engine change (server/port/nodes) must still invalidate stale lanes.
	writeStabilityPoolNodes(t, home, func(nodes []map[string]any) []map[string]any {
		nodes[0]["port"] = 8443
		return nodes
	})
	if poolLanesCurrent(home, state) {
		t.Fatal("engine node change must invalidate old generation lanes")
	}
	if _, err := poolLaneFromState(state, home, "acct_1", false, os.Getpid(), nil, 0); !errors.Is(err, errPoolGenerationChanged) {
		t.Fatalf("expected errPoolGenerationChanged after engine change, got %v", err)
	}
}

func writeLivePoolState(t *testing.T, home string, state *PoolStateFile) {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePoolFileAtomic(home, "state.json", raw); err != nil {
		t.Fatal(err)
	}
}

func TestResolvePoolTargetHealsGenerationChangeWithout503(t *testing.T) {
	home := t.TempDir()
	writeStabilityPoolNodes(t, home, nil)
	fp := PoolFingerprint(home)
	laneURL := "http://127.0.0.1:56798"
	base := PoolStateFile{
		Version: stateFileVersion,
		// 内核与 owner 均存活（当前测试进程）。
		OwnerPID:          os.Getpid(),
		CorePID:           os.Getpid(),
		ProxyURL:          "http://127.0.0.1:17890",
		ControllerPort:    1, // 不可达 controller，验证有界等待不会卡死
		Secret:            "test",
		StartedAt:         time.Now().UnixMilli(),
		EngineFingerprint: "stale-fingerprint-while-reloading",
		Lanes:             map[string]string{"acct_pool": laneURL},
	}
	writeLivePoolState(t, home, &base)

	mgr := NewManager(ManagerOptions{
		AIHomeDir:        home,
		Platform:         "darwin",
		DisableProbeLoop: true,
	})
	defer func() { _ = mgr.Close() }()

	// 120ms 后重载完成，写入匹配当前 EngineFingerprint 的 state。
	go func() {
		time.Sleep(120 * time.Millisecond)
		healed := base
		healed.EngineFingerprint = fp
		healed.SourceRevision = egresssource.Read(home).String()
		writeLivePoolState(t, home, &healed)
	}()

	start := time.Now()
	res, err := mgr.ResolveAccountEgress(context.Background(), ResolveAccountEgressOptions{
		Provider: "codex", AccountRef: "acct_pool", SkipProbe: true, NoAutoStart: true,
		HasExplicit: true, ExplicitBinding: &agyegress.Binding{Mode: agyegress.ModePool},
	})
	elapsed := time.Since(start)
	if err != nil || !res.OK || res.ProxyServer != laneURL {
		t.Fatalf("expected lane %s after transient generation change, got %+v err=%v (elapsed=%s)", laneURL, res, err, elapsed)
	}
	if elapsed < 100*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("unexpected heal timing: %s", elapsed)
	}
}

func TestResolvePoolTargetExplicitDenialFailsClosedImmediately(t *testing.T) {
	home := t.TempDir()
	writeStabilityPoolNodes(t, home, nil)
	fp := PoolFingerprint(home)
	state := &PoolStateFile{
		Version:           stateFileVersion,
		OwnerPID:          os.Getpid(),
		CorePID:           os.Getpid(),
		ProxyURL:          "http://127.0.0.1:17890",
		ControllerPort:    1,
		StartedAt:         time.Now().UnixMilli(),
		EngineFingerprint: fp,
		Lanes:             map[string]string{"acct_overflow": "http://127.0.0.1:56798"},
		LaneOverflow:      map[string]bool{"acct_overflow": true},
	}
	// LaneOverflow 在读取时按 lane == "" 重建（见 ReadLaneOverflow），显式空车道同理。
	state.Lanes["acct_overflow"] = ""
	writeLivePoolState(t, home, state)

	mgr := NewManager(ManagerOptions{
		AIHomeDir:        home,
		Platform:         "darwin",
		DisableProbeLoop: true,
	})
	defer func() { _ = mgr.Close() }()

	start := time.Now()
	res, err := mgr.ResolveAccountEgress(context.Background(), ResolveAccountEgressOptions{
		Provider: "codex", AccountRef: "acct_overflow", SkipProbe: true, NoAutoStart: true,
		HasExplicit: true, ExplicitBinding: &agyegress.Binding{Mode: agyegress.ModePool},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.OK || res.Error != laneOverflowReason {
		t.Fatalf("lane overflow denial must fail closed with %s, got %+v", laneOverflowReason, res)
	}
	if elapsed > 900*time.Millisecond {
		t.Fatalf("explicit denial must fail fast without bounded wait, took %s", elapsed)
	}
}

func TestResolvePoolTargetExplicitEmptyLaneFailsClosedImmediately(t *testing.T) {
	home := t.TempDir()
	writeStabilityPoolNodes(t, home, nil)
	fp := PoolFingerprint(home)
	state := &PoolStateFile{
		Version:           stateFileVersion,
		OwnerPID:          os.Getpid(),
		CorePID:           os.Getpid(),
		ProxyURL:          "http://127.0.0.1:17890",
		ControllerPort:    1,
		StartedAt:         time.Now().UnixMilli(),
		EngineFingerprint: fp,
		Lanes:             map[string]string{"acct_blocked": ""},
	}
	writeLivePoolState(t, home, state)

	mgr := NewManager(ManagerOptions{
		AIHomeDir:        home,
		Platform:         "darwin",
		DisableProbeLoop: true,
	})
	defer func() { _ = mgr.Close() }()

	start := time.Now()
	res, _ := mgr.ResolveAccountEgress(context.Background(), ResolveAccountEgressOptions{
		Provider: "codex", AccountRef: "acct_blocked", SkipProbe: true, NoAutoStart: true,
		HasExplicit: true, ExplicitBinding: &agyegress.Binding{Mode: agyegress.ModePool},
	})
	if res.OK || res.Reason != errPoolLaneBlocked.Error() {
		t.Fatalf("explicit empty lane denial must fail closed with %s, got %+v", errPoolLaneBlocked.Error(), res)
	}
	if elapsed := time.Since(start); elapsed > 900*time.Millisecond {
		t.Fatalf("explicit lane block must fail fast, took %s", elapsed)
	}
}

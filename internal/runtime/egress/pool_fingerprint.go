package egress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// PoolFingerprint covers the ordered inputs to the engine. A tag depends on
// its input position. Labels, geographic metadata and probe results are live
// projections, not reasons to tear down established connections.
func PoolFingerprint(home string) string {
	data, err := ReadProxyPoolData(home)
	if err != nil {
		return ""
	}
	return engineFingerprint(usablePoolNodes(data))
}

func engineFingerprint(nodes []ProxyNode) string {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, n := range nodes {
		options := make(map[string]any, len(n.Raw))
		for key, value := range n.Raw {
			switch key {
			case "name", "latencyAt", "latencyMs", "lastChecked", "countryCode", "countryFlag", "countryName", "updatedAt", "createdAt", "lastSyncedAt", "legacyNodeIds", "sourceNodeId", "subscriptionId", "ownerPid", "lifecycle", "available":
				continue
			}
			options[key] = value
		}
		options["id"] = NodeEntityID(n)
		if encoder.Encode(options) != nil {
			return ""
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Cross-process writes use atomic renames. Poll only metadata on the fast
// path; the normal maintenance tick also checks content for missed changes.
type sourceStamp struct {
	mtime int64
	size  int64
}

func poolSources(home string) [3]sourceStamp {
	var stamps [3]sourceStamp
	for i, path := range []string{"proxy-pool.json", "subscription-aggregator.json", "run/ssh-proxy-endpoints.json"} {
		if info, err := os.Stat(filepath.Join(home, path)); err == nil {
			stamps[i] = sourceStamp{info.ModTime().UnixNano(), info.Size()}
		}
	}
	return stamps
}

func (m *Manager) watchPoolSources(ctx context.Context, stamps [3]sourceStamp) {
	defer m.daemonWG.Done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			next := poolSources(m.aiHomeDir)
			if next == stamps || m.supervisor.IsStarting() {
				continue
			}
			stamps = next
			if !m.reloadPoolIfChanged(ctx) && m.supervisor.Ready() {
				// A rename or profile edit may change the allowed set without changing the engine.
				if err := m.ReconcileLanes(ctx); err != nil && m.logger != nil {
					m.logger("egress pool replan failed: " + err.Error())
				}
			}
			m.EmitChanged("pool-sources")
		}
	}
}

func (m *Manager) reloadPoolIfChanged(ctx context.Context) bool {
	if m == nil || m.supervisor == nil || ctx.Err() != nil {
		return false
	}
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	if m.supervisor.IsStarting() {
		return false
	}
	fingerprint := PoolFingerprint(m.aiHomeDir)
	if fingerprint == "" || fingerprint == m.poolFingerprint {
		return false
	}
	if !m.supervisor.Ready() && !HasAnyEgressPoolBinding(ctx, m.aiHomeDir) {
		m.poolFingerprint = fingerprint
		return false
	}
	if m.supervisor.Ready() {
		if state, err := ReadPoolStateFile(m.aiHomeDir); err == nil && state.EngineFingerprint == fingerprint {
			m.poolFingerprint = fingerprint
			return false
		}
		m.StopPool()
	}
	if result := m.StartPool(ctx); !result.OK {
		if m.logger != nil {
			m.logger("egress pool reload failed: " + result.Error)
		}
		return false
	}
	m.poolFingerprint = fingerprint
	return true
}

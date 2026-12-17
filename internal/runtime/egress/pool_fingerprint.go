package egress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egresssource"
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
func (m *Manager) watchPoolSources(ctx context.Context, stamps egresssource.Revision) {
	defer m.daemonWG.Done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			next := egresssource.Read(m.aiHomeDir)
			// A rejected first reconcile has no ready core to compare against.
			// Retry even if the new stamps were already seen during startup.
			if next == stamps && !m.supervisor.generationRetryPending() {
				continue
			}
			reloaded, busy := m.tryReloadPool(ctx)
			if busy {
				continue // Never consume an edit while another start/reload owns it.
			}
			if !reloaded && m.supervisor.Ready() {
				// A rename or profile edit may change the allowed set without changing the engine.
				if err := m.ReconcileLanes(ctx); errors.Is(err, errPoolGenerationChanged) {
					continue
				} else if err != nil && m.logger != nil {
					m.logger("egress pool replan failed: " + err.Error())
				}
			}
			stamps = next
			m.EmitChanged("pool-sources")
		}
	}
}

func (s *PoolSupervisor) generationRetryPending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retryGeneration
}

func (m *Manager) cachePoolFingerprint(fingerprint string) {
	m.poolMu.Lock()
	m.poolFingerprint = fingerprint
	m.poolMu.Unlock()
}

func (m *Manager) reloadPoolIfChanged(ctx context.Context) bool {
	reloaded, _ := m.tryReloadPool(ctx)
	return reloaded
}

func (m *Manager) tryReloadPool(ctx context.Context) (reloaded, busy bool) {
	if m == nil || m.supervisor == nil || ctx.Err() != nil {
		return false, false
	}
	// Reserve the reload, not a mutex: Start can re-enter maintenance and
	// needs daemonMu. No pool or generation lock spans controller I/O.
	s := m.supervisor
	s.mu.Lock()
	if s.startInFlight != nil || s.reloadInFlight {
		s.mu.Unlock()
		return false, true
	}
	s.reloadInFlight = true
	active, gen, retry := s.publishedState, s.generation, s.retryGeneration
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.reloadInFlight = false
		s.mu.Unlock()
	}()

	fingerprint := PoolFingerprint(m.aiHomeDir)
	if active != nil {
		// Compare with the actual build, never a sample taken before Start.
		if fingerprint != "" && active.EngineFingerprint == fingerprint && m.checkPoolGeneration(active) == nil {
			m.cachePoolFingerprint(fingerprint)
			return false, false
		}
		if !s.stopGeneration(active.CorePID, 0, active, false) {
			return false, true
		}
		gen++ // stopGeneration advanced exactly once; any later Stop cancels our start.
		m.EmitChanged("pool-stopped")
		m.cachePoolFingerprint("")
	} else if !retry {
		m.poolMu.Lock()
		unchanged := fingerprint == m.poolFingerprint
		m.poolMu.Unlock()
		if fingerprint == "" || unchanged {
			return false, false
		}
		if !HasAnyEgressPoolBinding(ctx, m.aiHomeDir) {
			m.cachePoolFingerprint(fingerprint)
			return false, false
		}
	}
	if fingerprint == "" || ctx.Err() != nil {
		return false, false
	}
	if result := s.start(ctx, &gen); !result.OK {
		if m.logger != nil {
			m.logger("egress pool reload failed: " + result.Error)
		}
		return false, false
	}
	m.touchPoolActivity()
	s.mu.Lock()
	built := s.publishedState
	s.mu.Unlock()
	if built != nil {
		m.cachePoolFingerprint(built.EngineFingerprint)
	}
	return true, false
}

package egress

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// TaskPoolNodeID reads the actual global selector, not a lane or just the
// listener. A running core can be on REJECT even with healthy nodes elsewhere.
// An empty ID means the selection is revoked; I/O errors are transient.
func (m *Manager) TaskPoolNodeID(ctx context.Context, state *PoolStateFile, nodes []ProxyNode) (string, error) {
	if m == nil || m.supervisor == nil || state == nil || state.ControllerPort <= 0 || state.Secret == "" {
		return "", errors.New("egress_pool_controller_unavailable")
	}
	m.supervisor.mu.Lock()
	current := m.supervisor.ownsTaskPoolLocked(state)
	m.supervisor.mu.Unlock()
	if !current {
		return "", nil
	}
	// Never let a stale core keep using old credentials between a source edit
	// and its reload. A label-only edit does not change this fingerprint.
	if state.EngineFingerprint == "" || state.EngineFingerprint != engineFingerprint(nodes) {
		return "", nil
	}
	ctrl := NewControllerClient(state.ControllerPort, state.Secret, m.httpClient)
	var selection struct {
		Now string `json:"now"`
	}
	path := "/proxies/" + url.PathEscape(poolGlobalGroup(state))
	if err := ctrl.doJSON(ctx, http.MethodGet, path, nil, &selection, time.Second); err != nil {
		return "", err
	}
	tag := strings.TrimSpace(selection.Now)
	if tag == "" || isRejectTarget(tag) {
		return "", nil
	}
	return state.NodeIDs[tag], nil
}

func (s *PoolSupervisor) ownsTaskPoolLocked(state *PoolStateFile) bool {
	return s.started && s.childAlive && s.ownerPID == state.OwnerPID && s.spawnedCorePID == state.CorePID &&
		s.controllerPort == state.ControllerPort && s.controllerSecret == state.Secret
}

// A task may hold an established tunnel for longer than the idle timer. Never
// let a late release from a stopped core decrement its successor's count.
func (m *Manager) RetainPoolLease(state *PoolStateFile) func() {
	s := m.supervisor
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownsTaskPoolLocked(state) {
		return nil
	}
	s.taskLeases++
	secret := s.controllerSecret
	return sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.controllerSecret == secret {
			m.touchPoolActivity()
			s.taskLeases--
		}
	})
}

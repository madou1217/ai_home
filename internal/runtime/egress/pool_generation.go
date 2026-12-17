package egress

import (
	"encoding/json"
	"errors"

	"github.com/madou1217/ai_home/internal/runtime/egresssource"
)

// Lanes and SourceRevision are mutable within one controller generation.
func samePoolGeneration(a, b *PoolStateFile) bool {
	return a != nil && b != nil && a.OwnerPID == b.OwnerPID && a.CorePID == b.CorePID &&
		a.StartedAt == b.StartedAt && a.ControllerPort == b.ControllerPort && a.Secret == b.Secret &&
		a.EngineFingerprint == b.EngineFingerprint
}

func (m *Manager) checkPoolGeneration(expected *PoolStateFile) error {
	m.generationMu.Lock()
	defer m.generationMu.Unlock()
	return m.checkPoolGenerationLocked(expected)
}

func (m *Manager) checkPoolGenerationLocked(expected *PoolStateFile) error {
	live, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if !samePoolGeneration(live, expected) {
		return errPoolGenerationChanged
	}
	return nil
}

func (m *Manager) publishPoolLanes(expected *PoolStateFile) error {
	m.generationMu.Lock()
	defer m.generationMu.Unlock()
	if err := m.checkPoolGenerationLocked(expected); err != nil {
		return err
	}
	if expected.SourceRevision != "" && expected.SourceRevision != egresssource.Read(m.aiHomeDir).String() {
		return errPoolGenerationChanged
	}
	return m.writePoolStateLocked(expected)
}

func (m *Manager) writePoolStateLocked(state *PoolStateFile) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil || writeStateFileAtomic(m.aiHomeDir, append(data, '\n')) != nil {
		return errors.New("egress_pool_state_write_failed")
	}
	return nil
}

// Cleanup also runs after exit, when ReadLivePoolState can no longer succeed.
func (m *Manager) removePoolGeneration(expected *PoolStateFile) {
	if expected == nil {
		return
	}
	m.generationMu.Lock()
	defer m.generationMu.Unlock()
	state, _ := ReadPoolStateFile(m.aiHomeDir)
	if samePoolGeneration(state, expected) {
		_ = RemovePoolStateFile(m.aiHomeDir)
	}
}

// Lock order is generationMu -> supervisor.mu. Never hold supervisor.mu
// across disk I/O or ReadLivePoolState (its pidAlive callback takes mu).
func (s *PoolSupervisor) publishInitialPoolState(gen uint64, state *PoolStateFile, names []string, index int) error {
	m := s.mgr
	m.generationMu.Lock()
	defer m.generationMu.Unlock()
	s.mu.Lock()
	if s.generation != gen || !s.childAlive || s.spawnedCorePID != state.CorePID {
		s.mu.Unlock()
		return errors.New("egress_pool_stopped_during_start")
	}
	// Register before writing: concurrent exit waits for this write before cleanup.
	s.publishedState = state
	s.nodeNames = append([]string(nil), names...)
	s.activeNodeIndex = index
	s.mu.Unlock()
	return m.writePoolStateLocked(state)
}

func (s *PoolSupervisor) markPoolReady(gen uint64, initial *PoolStateFile) error {
	m := s.mgr
	m.generationMu.Lock()
	defer m.generationMu.Unlock()
	live, _ := ReadLivePoolState(m.aiHomeDir, m.pidAlive)
	if !samePoolGeneration(live, initial) || live.SourceRevision != egresssource.Read(m.aiHomeDir).String() {
		return errPoolGenerationChanged
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != gen || !s.childAlive || s.publishedState != initial {
		return errors.New("egress_pool_stopped_during_start")
	}
	s.started = true
	return nil
}

//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"errors"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

func (m *Mutator) JournalStorage(ctx context.Context) (journal.StorageStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() || m.log == nil || len(m.writers) != 0 {
		return journal.StorageStats{}, errors.New("offline bound authority required")
	}
	return m.log.StorageStats(ctx)
}
func (m *Mutator) CompactJournal(ctx context.Context, r journal.CompactRequest) (journal.CompactResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() || m.log == nil || m.poisoned || m.recoveryRequired || len(m.writers) != 0 {
		return journal.CompactResult{}, errors.New("offline bound authority required")
	}
	out, err := m.log.CompactTerminal(ctx, r)
	if err != nil {
		return out, err
	}
	if !m.rootValid() {
		m.poisoned = true
		return out, stale()
	}
	return out, nil
}
func (m *Mutator) ReclaimJournal(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() || m.log == nil || m.poisoned || m.recoveryRequired || len(m.writers) != 0 {
		return errors.New("offline bound authority required")
	}
	err := m.log.ReclaimSpace(ctx)
	if !m.rootValid() {
		m.poisoned = true
		return errors.Join(err, stale())
	}
	return err
}

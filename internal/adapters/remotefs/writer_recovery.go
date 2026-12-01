//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// The mutator mutex and exclusive authority lease protect all calls below.
func (m *Mutator) registerWriterGuard(ctx context.Context, id string, r p.MountWriteOpenRequest) error {
	if err := m.log.BeginWriterGuard(ctx, id, r.Path, r.ParentIdentity, r.Identity); err != nil {
		m.poisoned = true
		return errors.Join(journal.ErrUnresolved, err)
	}
	return nil
}
func (m *Mutator) finishWriterClose(id string, closeErr error) error {
	if closeErr != nil {
		m.poisoned = true
		return errors.Join(journal.ErrUnresolved, closeErr)
	}
	return m.finishWriterGuards([]string{id})
}

func (m *Mutator) finishWriterGuards(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	// A consumed descriptor must not be retried; if removing its guard
	// fails, leave the durable evidence for offline review.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !m.rootValid() {
		m.poisoned = true
		return errors.Join(journal.ErrUnresolved, stale())
	}
	if err := m.log.CompleteWriterGuards(ctx, ids); err != nil {
		m.poisoned = true
		return errors.Join(journal.ErrUnresolved, err)
	}
	return nil
}

type WriterRecoveryObservation struct {
	Guard             journal.WriterGuard `json:"guard"`
	Current           Observation         `json:"current"`
	SameFileIdentity  bool                `json:"sameFileIdentity"`
	ObservationSHA256 string              `json:"observationSha256"`
}

func (m *Mutator) writerObservation(g journal.WriterGuard) (WriterRecoveryObservation, error) {
	ob := WriterRecoveryObservation{Guard: g, Current: m.observe(g.Path, g.ParentIdentity, 0, 0, false)}
	ob.SameFileIdentity = ob.Current.Metadata != nil && ob.Current.Metadata.Identity == g.FileIdentity
	if !m.rootValid() {
		return WriterRecoveryObservation{}, stale()
	}
	raw, err := json.Marshal(ob)
	if err != nil {
		return WriterRecoveryObservation{}, err
	}
	sum := sha256.Sum256(raw)
	ob.ObservationSHA256 = hex.EncodeToString(sum[:])
	return ob, nil
}

// InspectWriterRecovery observes uncertain descriptor records without inferring
// that any bytes survived or reopening write admission.
func (m *Mutator) InspectWriterRecovery(ctx context.Context) ([]WriterRecoveryObservation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return nil, stale()
	}
	if len(m.writers) != 0 {
		return nil, errors.New("offline authority required")
	}
	guards, err := m.log.PendingWriterGuards(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]WriterRecoveryObservation, 0, len(guards))
	for _, g := range guards {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ob, err := m.writerObservation(g)
		if err != nil {
			return nil, err
		}
		out = append(out, ob)
	}
	return out, nil
}

// AcknowledgeWriterRecovery requires a fresh observation and explicit review.
// It preserves the original evidence and cannot acknowledge mutation intents.
func (m *Mutator) AcknowledgeWriterRecovery(ctx context.Context, id, digest, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return stale()
	}
	if m.poisoned || len(m.writers) != 0 {
		return errors.New("reopen the authority offline before acknowledgement")
	}
	guards, err := m.log.PendingWriterGuards(ctx)
	if err != nil {
		return err
	}
	for _, g := range guards {
		if g.ID != id {
			continue
		}
		ob, err := m.writerObservation(g)
		if err != nil {
			return err
		}
		if ob.ObservationSHA256 != digest {
			return errors.New("writer observation changed; inspect again")
		}
		if err = m.log.AcknowledgeWriterGuard(ctx, id, digest, note); err != nil {
			return err
		}
		remaining, err := m.log.HasWriterGuards(ctx)
		if err != nil {
			m.recoveryRequired = true
			return err
		}
		m.recoveryRequired = remaining
		return nil
	}
	return errors.New("writer descriptor is not pending acknowledgement")
}

func (m *Mutator) InspectWriterRecoveryAudit(ctx context.Context, after string, limit int) ([]journal.WriterGuard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return nil, stale()
	}
	if len(m.writers) != 0 {
		return nil, errors.New("offline authority required")
	}
	return m.log.WriterGuardAudit(ctx, after, limit)
}

package networkfabric

import (
	"context"
	"net"

	"github.com/madou1217/ai_home/core/network"
)

// beginTrustMutation reserves the single-writer trust gate for peer and records
// the in-flight trust mutation.
//
// It returns a cleanup function that the caller must invoke once the mutation
// has been fully applied. The caller keeps this guard until after the peer has
// been detached and its transport closed, and it must never hold m.mu while the
// cleanup runs: the cleanup takes m.mu only briefly to publish the new trust
// state.
func (m *Manager) beginTrustMutation(ctx context.Context, peer network.NodeID) (func(), error) {
	release, err := m.trustWriters.acquire(ctx)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		release()
		return nil, net.ErrClosed
	}
	m.trustUpdating = peer
	m.trustMutations.Add(1)
	m.mu.Unlock()

	return func() {
		m.mu.Lock()
		m.trustUpdating = ""
		m.trustRevision++
		m.mu.Unlock()

		release()
		m.trustMutations.Done()
	}, nil
}

package networkfabric

import (
	"context"

	"github.com/madou1217/ai_home/core/network"
)

type ClipboardKeyRecoveryStore interface {
	RecoverClipboardKeyConflict(context.Context, network.NodeID, uint64, string) (uint64, bool, error)
}

// RecoverClipboardKeyConflict is an explicit local administrative operation.
// It never accepts remote network requests. It retires a conflicting local
// trust epoch, closing all affected channels (including dependent relays).
// The caller must explicitly coordinate recovery on the intended peer before
// a fresh key negotiation. The old key is never restored. Exact retries
// after a committed recovery do not invalidate newly registered channels.
func (m *Manager) RecoverClipboardKeyConflict(ctx context.Context, peer network.NodeID, expected uint64, id string) (uint64, error) {
	if peer == m.id || peer == "" {
		return 0, network.ErrIdentity
	}
	store, ok := m.store.(ClipboardKeyRecoveryStore)
	if !ok {
		return 0, ErrClipboardKeyExchange
	}
	finish, err := m.beginTrustMutation(ctx, peer)
	if err != nil {
		return 0, err
	}
	defer finish()
	epoch, changed, err := store.RecoverClipboardKeyConflict(ctx, peer, expected, id)
	if err != nil {
		return 0, err
	}
	if changed {
		m.invalidateTrustChannels(peer)
	}
	return epoch, nil
}

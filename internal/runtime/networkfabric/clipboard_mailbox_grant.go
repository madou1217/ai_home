package networkfabric

import (
	"context"
	"net"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// WithClipboardMailboxGrant serializes a bounded local mailbox operation
// with trust mutations in the owning manager. Never pass network I/O or
// a reentrant Manager trust operation as work. The HTTP adapter must consume
// a fresh token per request before calling this internal port.
// A successful DB operation can precede cancellation or lost HTTP receipt;
// callers use exact envelope retries, not automatic rollback.
func (m *Manager) WithClipboardMailboxGrant(ctx context.Context, g network.ClipboardServiceGrant, recipient network.NodeID, work func(context.Context) error) error {
	if m == nil || work == nil || g.Issuer != m.id || !network.ValidNodeID(g.Subject) || g.Subject == m.id || !g.Operation.Valid() || g.ExpiresAt <= time.Now().Unix() {
		return network.ErrClipboardServiceToken
	}
	if g.Operation == network.ClipboardSyncPush {
		if !network.ValidNodeID(recipient) || recipient == g.Subject || recipient == m.id {
			return network.ErrIdentity
		}
	} else if recipient != "" {
		return network.ErrIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ctx, expire := context.WithDeadline(ctx, time.Unix(g.ExpiresAt, 0))
	defer expire()
	release, err := m.trustWriters.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return net.ErrClosed
	}
	m.trustMutations.Add(1)
	m.mu.Unlock()
	defer m.trustMutations.Done()
	r, err := m.authorize(ctx, g.Subject, network.ClipboardE2EESyncService)
	if err != nil {
		return err
	}
	if r.Epoch != g.Epoch {
		return network.ErrEpoch
	}
	if recipient != "" {
		if _, err = m.authorize(ctx, recipient, network.ClipboardE2EESyncService); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = work(ctx); err != nil {
		return err
	}
	return ctx.Err()
}

// CheckClipboardServicePeer verifies an existing service trust epoch before
// and after a separate pinned HTTPS operation. This is admission, not a
// subscription to revocation of an already transmitted HTTP request.
func (m *Manager) CheckClipboardServicePeer(ctx context.Context, peer network.NodeID, epoch uint64) error {
	if m == nil || peer == m.id || epoch == 0 {
		return network.ErrIdentity
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return net.ErrClosed
	}
	if m.trustUpdating != "" {
		m.mu.Unlock()
		return network.ErrEpoch
	}
	revision := m.trustRevision
	m.mu.Unlock()
	r, err := m.authorize(ctx, peer, network.ClipboardE2EESyncService)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	if m.trustUpdating != "" || m.trustRevision != revision || r.Epoch != epoch {
		return network.ErrEpoch
	}
	return ctx.Err()
}

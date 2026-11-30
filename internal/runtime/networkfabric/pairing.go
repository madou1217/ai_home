package networkfabric

import (
	"context"
	"crypto/ed25519"
	"github.com/madou1217/ai_home/core/network"
)

// BeginPair records a pending peer. Public keys must come from the intended
// peer; no network request can invoke these local administrative methods.
func (m *Manager) BeginPair(ctx context.Context, key ed25519.PublicKey) (network.NodeID, error) {
	id, err := network.DeriveNodeID(key)
	if err != nil {
		return "", err
	}
	r := network.TrustRecord{Node: id, Key: key, State: network.Pending, Epoch: 1}
	return id, m.ApplyTrust(ctx, r, 0)
}

// ConfirmPair requires the independently verified full Node ID, not a short
// mutable hostname or a network-advertised address. The TLS handshake later
// proves possession of the pinned private key.
func (m *Manager) ConfirmPair(ctx context.Context, id, confirmed network.NodeID, services []network.ServiceID, expected uint64) error {
	if id != confirmed {
		return network.ErrIdentity
	}
	r, err := m.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if r.State != network.Pending {
		return network.ErrTrust
	}
	if r.Epoch != expected {
		return network.ErrEpoch
	}
	r.State = network.Trusted
	r.Epoch++
	r.AllowedServices = make(map[network.ServiceID]bool, len(services))
	for _, service := range services {
		if !network.ValidServiceID(service) {
			return network.ErrService
		}
		r.AllowedServices[service] = true
	}
	return m.ApplyTrust(ctx, r, expected)
}

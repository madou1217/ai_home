// Package networkfabric owns mutually authenticated application channels.
// It is not a VPN, router or proof of the underlying network path.
package networkfabric

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"net"
	"sync"

	"github.com/madou1217/ai_home/core/network"
)

type IdentityStore interface {
	AcquireManager() (func(), error)
	Identity(context.Context) (ed25519.PrivateKey, error)
	Get(context.Context, network.NodeID) (network.TrustRecord, error)
	Put(context.Context, network.TrustRecord, uint64) error
}

type Manager struct {
	store    IdentityStore
	release  func()
	id       network.NodeID
	cert     tls.Certificate
	mu       sync.Mutex
	closed   bool
	sessions map[*Channel]struct{}
}

func New(ctx context.Context, store IdentityStore) (*Manager, error) {
	if store == nil {
		return nil, errors.New("network identity store required")
	}
	release, err := store.AcquireManager()
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			release()
		}
	}()
	key, err := store.Identity(ctx)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, network.ErrIdentity
	}
	id, err := network.DeriveNodeID(key.Public().(ed25519.PublicKey))
	if err != nil {
		return nil, err
	}
	cert, err := deviceCertificate(key, id)
	if err != nil {
		return nil, err
	}
	keep = true
	return &Manager{store: store, release: release, id: id, cert: cert, sessions: make(map[*Channel]struct{})}, nil
}
func (m *Manager) NodeID() network.NodeID { return m.id }
func (m *Manager) PublicKey() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), m.cert.PrivateKey.(ed25519.PrivateKey).Public().(ed25519.PublicKey)...)
}

// ApplyTrust is an explicit administrative operation. No auto-pairing occurs.
// All changes are serialized with connection registration and close local
// connections to that peer. Run one manager per installation; other processes
// must not mutate the trust store while the manager is active.
func (m *Manager) ApplyTrust(ctx context.Context, r network.TrustRecord, expected uint64) error {
	r = network.CloneTrust(r)
	if r.Node == m.id {
		return network.ErrIdentity
	}
	if err := network.ValidateTrustRecord(r); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	if err := m.store.Put(ctx, r, expected); err != nil {
		return err
	}
	for c := range m.sessions {
		if c.peer == r.Node {
			delete(m.sessions, c)
			c.abort()
		}
	}
	return nil
}

func (m *Manager) Revoke(ctx context.Context, peer network.NodeID, expected uint64) error {
	r, err := m.store.Get(ctx, peer)
	if err != nil {
		return err
	}
	if r.Epoch != expected {
		return network.ErrEpoch
	}
	r.State = network.Revoked
	r.Epoch++
	r.AllowedServices = nil
	return m.ApplyTrust(ctx, r, expected)
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	for c := range m.sessions {
		delete(m.sessions, c)
		c.abort()
	}
	m.release()
	return nil
}

func (m *Manager) authorize(ctx context.Context, peer network.NodeID, service network.ServiceID) (network.TrustRecord, error) {
	r, err := m.store.Get(ctx, peer)
	if err != nil {
		return r, err
	}
	if err = network.ValidateTrustRecord(r); err != nil {
		return r, err
	}
	if r.Node != peer {
		return r, network.ErrIdentity
	}
	if r.State == network.Revoked {
		return r, network.ErrRevoked
	}
	if r.State != network.Trusted {
		return r, network.ErrTrust
	}
	if !r.AllowedServices[service] {
		return r, network.ErrService
	}
	return r, nil
}

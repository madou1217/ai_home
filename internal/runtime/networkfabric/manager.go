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
	"sync/atomic"

	"github.com/madou1217/ai_home/core/network"
)

type IdentityStore interface {
	AcquireManager() (func(), error)
	Identity(context.Context) (ed25519.PrivateKey, error)
	Get(context.Context, network.NodeID) (network.TrustRecord, error)
	Put(context.Context, network.TrustRecord, uint64) error
}

type Manager struct {
	store             IdentityStore
	release           func()
	id                network.NodeID
	cert              tls.Certificate
	mu                sync.Mutex
	trustWriters      registryWriteGate
	trustUpdating     network.NodeID
	trustRevision     uint64
	trustMutations    sync.WaitGroup
	closed            bool
	quicListeners     map[*QUICProbeListener]bool
	sessions          map[*Channel]struct{}
	sessionSequence   uint64
	bulkHealth        bulkHealthCounters
	relayBytes        atomic.Uint64
	pending           map[*pendingHandshake]struct{}
	handshakes        sync.WaitGroup
	transportClosures sync.WaitGroup
	closeDone         chan struct{}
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
	return &Manager{store: store, release: release, id: id, cert: cert, trustWriters: newRegistryWriteGate(), sessions: make(map[*Channel]struct{}), pending: make(map[*pendingHandshake]struct{}), closeDone: make(chan struct{})}, nil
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
	finish, err := m.beginTrustMutation(ctx, r.Node)
	if err != nil {
		return err
	}
	defer finish()
	// The write guard excludes new registrations for this peer, not
	// unrelated sessions or state readers. Existing channels stay live
	// until the durable CAS succeeds, as before.
	if err := m.store.Put(ctx, r, expected); err != nil {
		return err
	}
	m.invalidateTrustChannels(r.Node)
	return nil
}

// invalidateTrustChannels must run while the trust mutation gate is held.
func (m *Manager) invalidateTrustChannels(peer network.NodeID) {
	m.mu.Lock()
	// Mark affected channels closed under the registration lock. In particular,
	// an inner relay channel depends on its authenticated outer coordinator.
	// Never close a transport while holding m.mu: its raw net.Conn may itself
	// be a Channel whose Close reenters this manager.
	affected := map[*Channel]bool{}
	for c := range m.sessions {
		if c.peer == peer {
			affected[c] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for c := range m.sessions {
			if raw, ok := c.raw.(*Channel); ok && affected[raw] && !affected[c] {
				affected[c] = true
				changed = true
			}
		}
	}
	closing := make([]*Channel, 0, len(affected))
	for c := range affected {
		if m.detachLocked(c) {
			closing = append(closing, c)
		}
	}
	m.mu.Unlock()
	for _, c := range closing {
		m.closeTransport(c)
	}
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

// Close cancels both registered channels and in-flight handshakes before
// releasing the installation lease. Concurrent Close calls wait for completion.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		done := m.closeDone
		m.mu.Unlock()
		<-done
		return nil
	}
	m.closed = true
	listeners := make([]*QUICProbeListener, 0, len(m.quicListeners))
	for listener := range m.quicListeners {
		listeners = append(listeners, listener)
	}
	closing := make([]*Channel, 0, len(m.sessions))
	for c := range m.sessions {
		if m.detachLocked(c) {
			closing = append(closing, c)
		}
	}
	pending := make([]net.Conn, 0, len(m.pending))
	for p := range m.pending {
		pending = append(pending, p.raw)
	}
	m.mu.Unlock()
	for _, listener := range listeners {
		listener.Close()
	}
	for _, c := range closing {
		m.closeTransport(c)
	}
	// Pending raw connections may also wrap registered Channels.
	for _, raw := range pending {
		_ = raw.Close()
	}
	m.handshakes.Wait()
	m.trustMutations.Wait()
	m.transportClosures.Wait()
	m.release()
	close(m.closeDone)
	return nil
}

// detachLocked is the only transition that removes and invalidates a Channel.
// Add is serialized with Close's closed transition, so all transport
// closures are joined before releasing the identity-directory lease.
func (m *Manager) detachLocked(c *Channel) bool {
	delete(m.sessions, c)
	if !c.closed.CompareAndSwap(false, true) {
		return false
	}
	close(c.done)
	m.transportClosures.Add(1)
	return true
}
func (m *Manager) closeTransport(c *Channel) {
	defer m.transportClosures.Done()
	_ = c.raw.Close()
}

type pendingHandshake struct{ raw net.Conn }

var ErrCapacity = errors.New("network_fabric_connection_capacity")

const maxPendingHandshakes = 32
const maxActiveChannels = 256

func (m *Manager) beginHandshake(raw net.Conn) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, net.ErrClosed
	}
	if len(m.pending) >= maxPendingHandshakes || len(m.sessions) >= maxActiveChannels {
		return nil, ErrCapacity
	}
	p := &pendingHandshake{raw: raw}
	m.pending[p] = struct{}{}
	m.handshakes.Add(1)
	return func() { m.mu.Lock(); delete(m.pending, p); m.mu.Unlock(); m.handshakes.Done() }, nil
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

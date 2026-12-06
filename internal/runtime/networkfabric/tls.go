package networkfabric

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

func deviceCertificate(key ed25519.PrivateKey, id network.NodeID) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: string(id)}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// Dial/Accept take ownership of the already-connected transport. The caller
// chooses the route. Neither TLS nor its peer identity proves a P2P route.
func (m *Manager) Dial(ctx context.Context, raw net.Conn, target network.NodeID, service network.ServiceID) (*Channel, error) {
	if target == "" {
		if raw != nil {
			raw.Close()
		}
		return nil, network.ErrIdentity
	}
	return m.handshake(ctx, raw, target, service, false)
}
func (m *Manager) Accept(ctx context.Context, raw net.Conn, service network.ServiceID) (*Channel, error) {
	return m.handshake(ctx, raw, "", service, true)
}

// acceptDispatched performs a single-layer ALPN-dispatched Fabric mTLS server
// handshake across an explicit allowlist of registered services.
func (m *Manager) acceptDispatched(ctx context.Context, raw net.Conn, allowed map[network.ServiceID]bool) (result *Channel, err error) {
	if raw == nil {
		return nil, network.ErrIdentity
	}
	defer func() {
		if result == nil {
			raw.Close()
		}
	}()
	if len(allowed) == 0 {
		return nil, network.ErrService
	}
	finish, e := m.beginHandshake(raw)
	if e != nil {
		return nil, e
	}
	defer finish()

	protos := make([]string, 0, len(allowed))
	for svc, ok := range allowed {
		if !ok || !network.ValidServiceID(svc) {
			continue
		}
		protos = append(protos, "aih-fabric/1/"+string(svc))
	}
	if len(protos) == 0 {
		return nil, network.ErrService
	}
	sort.Strings(protos)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var peer network.NodeID
	var service network.ServiceID
	var epoch uint64
	config := &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{m.cert},
		NextProtos:             protos,
		ClientAuth:             tls.RequireAnyClientCert,
		SessionTicketsDisabled: true,
	}
	config.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) != 1 || !strings.HasPrefix(cs.NegotiatedProtocol, "aih-fabric/1/") {
			return network.ErrIdentity
		}
		svc := network.ServiceID(strings.TrimPrefix(cs.NegotiatedProtocol, "aih-fabric/1/"))
		if !allowed[svc] || !network.ValidServiceID(svc) {
			return network.ErrService
		}
		cert := cs.PeerCertificates[0]
		key, ok := cert.PublicKey.(ed25519.PublicKey)
		if !ok {
			return network.ErrIdentity
		}
		id, e := network.DeriveNodeID(key)
		if e != nil || id == m.id {
			return network.ErrIdentity
		}
		now := time.Now()
		if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
			return network.ErrIdentity
		}
		r, e := m.authorize(ctx, id, svc)
		if e != nil {
			return e
		}
		if !r.Key.Equal(key) {
			return network.ErrIdentity
		}
		peer, service, epoch = id, svc, r.Epoch
		return nil
	}

	conn := tls.Server(raw, config)
	if err = conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err = raw.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Now()) })
	defer stop()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	if m.trustUpdating == peer {
		m.mu.Unlock()
		return nil, network.ErrEpoch
	}
	revision := m.trustRevision
	m.mu.Unlock()

	r, err := m.authorize(ctx, peer, service)
	if err != nil {
		return nil, err
	}
	if r.Epoch != epoch {
		return nil, network.ErrEpoch
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if m.trustUpdating == peer || m.trustRevision != revision {
		m.mu.Unlock()
		return nil, network.ErrEpoch
	}
	if len(m.sessions) >= maxActiveChannels {
		m.mu.Unlock()
		return nil, ErrCapacity
	}
	if outer, ok := raw.(*Channel); ok && outer.closed.Load() {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	m.sessionSequence++
	c := &Channel{manager: m, tls: conn, raw: raw, peer: peer, service: service, epoch: epoch, done: make(chan struct{}), sequence: m.sessionSequence, incoming: true}
	m.sessions[c] = struct{}{}
	m.mu.Unlock()

	if _, err = c.Write([]byte{1}); err != nil {
		c.Close()
		return nil, err
	}
	if !stop() || ctx.Err() != nil {
		c.Close()
		return nil, context.DeadlineExceeded
	}
	if err = raw.SetDeadline(time.Time{}); err != nil {
		c.Close()
		return nil, err
	}
	m.mu.Lock()
	if m.closed || c.closed.Load() {
		m.mu.Unlock()
		c.Close()
		return nil, net.ErrClosed
	}
	c.readyAt = time.Now()
	c.ready.Store(true)
	m.mu.Unlock()
	return c, nil
}

func (m *Manager) handshake(ctx context.Context, raw net.Conn, target network.NodeID, service network.ServiceID, server bool) (result *Channel, err error) {
	if raw == nil {
		return nil, network.ErrIdentity
	}
	defer func() {
		if result == nil {
			raw.Close()
		}
	}()
	finish, e := m.beginHandshake(raw)
	if e != nil {
		return nil, e
	}
	defer finish()
	if !network.ValidServiceID(service) || target == m.id {
		return nil, network.ErrService
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	protocol := "aih-fabric/1/" + string(service)
	var peer network.NodeID
	var epoch uint64
	config := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{m.cert}, NextProtos: []string{protocol}, SessionTicketsDisabled: true}
	// Certificate pinning replaces WebPKI only in this dedicated device channel.
	// VerifyConnection is mandatory on both endpoints and cannot be overridden.
	if server {
		config.ClientAuth = tls.RequireAnyClientCert
	} else {
		config.InsecureSkipVerify = true
	}
	config.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) != 1 || cs.NegotiatedProtocol != protocol {
			return network.ErrIdentity
		}
		cert := cs.PeerCertificates[0]
		key, ok := cert.PublicKey.(ed25519.PublicKey)
		if !ok {
			return network.ErrIdentity
		}
		id, e := network.DeriveNodeID(key)
		if e != nil || id == m.id || (target != "" && id != target) {
			return network.ErrIdentity
		}
		now := time.Now()
		if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
			return network.ErrIdentity
		}
		r, e := m.authorize(ctx, id, service)
		if e != nil {
			return e
		}
		if !r.Key.Equal(key) {
			return network.ErrIdentity
		}
		peer, epoch = id, r.Epoch
		return nil
	}
	var conn *tls.Conn
	if server {
		conn = tls.Server(raw, config)
	} else {
		conn = tls.Client(raw, config)
	}
	if err = conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	// TLS 1.3 clients can finish locally before the server has accepted their
	// certificate. Require an authenticated server-ready byte before returning.
	deadline, _ := ctx.Deadline()
	if err = raw.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Now()) })
	defer stop()
	if !server {
		var ready [1]byte
		if _, err = io.ReadFull(conn, ready[:]); err != nil {
			return nil, err
		}
		if ready[0] != 1 {
			return nil, network.ErrTrust
		}
	}
	// Snapshot the mutation revision before reading trust outside the
	// global session lock. A racing trust update cannot register stale
	// authorization: an in-flight update of this peer or changed revision
	// invalidates the result before we publish the channel.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	if m.trustUpdating == peer {
		m.mu.Unlock()
		return nil, network.ErrEpoch
	}
	revision := m.trustRevision
	m.mu.Unlock()
	r, err := m.authorize(ctx, peer, service)
	if err != nil {
		return nil, err
	}
	if r.Epoch != epoch {
		return nil, network.ErrEpoch
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if m.trustUpdating == peer || m.trustRevision != revision {
		m.mu.Unlock()
		return nil, network.ErrEpoch
	}
	if len(m.sessions) >= maxActiveChannels {
		m.mu.Unlock()
		return nil, ErrCapacity
	}
	if outer, ok := raw.(*Channel); ok && outer.closed.Load() {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	m.sessionSequence++
	c := &Channel{manager: m, tls: conn, raw: raw, peer: peer, service: service, epoch: epoch, done: make(chan struct{}), sequence: m.sessionSequence, incoming: server}
	m.sessions[c] = struct{}{}
	m.mu.Unlock()
	if server {
		if _, err = c.Write([]byte{1}); err != nil {
			c.Close()
			return nil, err
		}
	}
	if !stop() || ctx.Err() != nil {
		c.Close()
		return nil, context.DeadlineExceeded
	}
	if err = raw.SetDeadline(time.Time{}); err != nil {
		c.Close()
		return nil, err
	}
	// Only publish ready after the authenticated ready exchange and deadline
	// reset have completed. Serialize with revoke/close, without I/O under lock.
	m.mu.Lock()
	if m.closed || c.closed.Load() {
		m.mu.Unlock()
		c.Close()
		return nil, net.ErrClosed
	}
	c.readyAt = time.Now()
	c.ready.Store(true)
	m.mu.Unlock()
	return c, nil
}

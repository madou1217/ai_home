package networkfabric

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

const ClipboardBulkService network.ServiceID = "clipboard-bulk"

func quicBusinessService(s network.ServiceID) bool {
	return relayBusinessService(s) || s == ClipboardBulkService
}

const quicALPN = "aih-fabric-quic/1"

func (m *Manager) quicTLS(ctx context.Context, target network.NodeID, server bool) *tls.Config {
	return m.quicTLSService(ctx, target, server, ProbeService)
}
func (m *Manager) quicTLSService(ctx context.Context, target network.NodeID, server bool, service network.ServiceID) *tls.Config {
	return m.quicTLSConfig(ctx, target, server, service, false)
}

const bulkMuxALPN = "aih-fabric-quic-clipboard-bulk-mux/1"
const bulkMuxHealthALPN = "aih-fabric-quic-clipboard-bulk-mux-health/1"
const bulkMuxIdleALPN = "aih-fabric-quic-clipboard-bulk-mux-idle/1"

// The combined protocol adds task-local idle maintenance on top of reuse
// authentication. Only shared clients offer it; older servers negotiate one of
// the remaining protocols and preserve ordinary bulk transfer without idle.
const bulkMuxSharedIdleALPN = "aih-fabric-quic-clipboard-bulk-mux-shared-idle/1"

func (m *Manager) quicTLSBulkShared(ctx context.Context, target network.NodeID) *tls.Config {
	cfg := m.quicTLSConfig(ctx, target, false, ClipboardBulkService, true)
	cfg.NextProtos = []string{bulkMuxSharedIdleALPN, bulkMuxHealthALPN, bulkMuxALPN}
	return cfg
}

func quicServiceALPN(service network.ServiceID) string {
	switch service {
	case ProbeService:
		return quicALPN
	case ClipboardBulkService:
		return "aih-fabric-quic-clipboard-bulk/1"
	case ClipboardTextService:
		return "aih-fabric-quic-clipboard-text/1"
	default:
		return "aih-fabric-quic/1/" + string(service)
	}
}

func (m *Manager) quicTLSConfig(ctx context.Context, target network.NodeID, server bool, service network.ServiceID, mux bool) *tls.Config {
	alpn := quicServiceALPN(service)

	if mux && service == ClipboardBulkService {
		alpn = bulkMuxALPN
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{m.cert}, NextProtos: []string{alpn}, SessionTicketsDisabled: true}
	if server && service == ClipboardBulkService {
		cfg.NextProtos = []string{bulkMuxSharedIdleALPN, bulkMuxIdleALPN, bulkMuxHealthALPN, bulkMuxALPN, alpn}
	}

	if server {
		cfg.ClientAuth = tls.RequireAnyClientCert
	} else {
		cfg.InsecureSkipVerify = true
	}
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		bulkMuxProto := cs.NegotiatedProtocol == bulkMuxALPN || cs.NegotiatedProtocol == bulkMuxHealthALPN || cs.NegotiatedProtocol == bulkMuxIdleALPN || cs.NegotiatedProtocol == bulkMuxSharedIdleALPN
		bulkMuxOK := service == ClipboardBulkService && ((server && bulkMuxProto) || (mux && (cs.NegotiatedProtocol == bulkMuxHealthALPN || cs.NegotiatedProtocol == bulkMuxIdleALPN || cs.NegotiatedProtocol == bulkMuxSharedIdleALPN)))
		if (cs.NegotiatedProtocol != alpn && !bulkMuxOK) || len(cs.PeerCertificates) != 1 {
			return network.ErrIdentity
		}
		cert := cs.PeerCertificates[0]
		key, ok := cert.PublicKey.(ed25519.PublicKey)
		if !ok {
			return network.ErrIdentity
		}
		id, e := network.DeriveNodeID(key)
		if e != nil || id == m.id || (target != "" && target != id) {
			return network.ErrIdentity
		}
		now := time.Now()
		if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
			return network.ErrIdentity
		}
		m.mu.Lock()
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return net.ErrClosed
		}
		r, e := m.authorize(ctx, id, service)
		if e != nil {
			return e
		}
		if !key.Equal(r.Key) {
			return network.ErrIdentity
		}
		return nil
	}
	return cfg
}
func quicConfig() *quic.Config {
	return &quic.Config{HandshakeIdleTimeout: 5 * time.Second, MaxIdleTimeout: 15 * time.Second, MaxIncomingStreams: 1, MaxIncomingUniStreams: -1, InitialStreamReceiveWindow: 64 << 10, MaxStreamReceiveWindow: 256 << 10, InitialConnectionReceiveWindow: 128 << 10, MaxConnectionReceiveWindow: 512 << 10}
}

// Only the bulk service needs a longer authenticated post-body receipt.
func quicServiceConfig(service network.ServiceID) *quic.Config {
	if service != ProbeService && service != ClipboardTextService && service != ClipboardBulkService {
		return quicSessionConfig(service)
	}
	cfg := quicConfig()
	if service == ClipboardBulkService {
		cfg.KeepAlivePeriod = 5 * time.Second
	}
	return cfg
}

// quicSessionConfig returns the persistent Fabric session QUIC configuration:
// 15s keepalive and 60s idle timeout. Active QUIC connection migration is not
// invoked (quic-go v0.66 never migrates implicitly without explicit Path API
// calls), so route changes go through explicit fail-closed rebinding and
// re-authorization via AddressChangeWatcher.
func quicSessionConfig(service network.ServiceID) *quic.Config {
	maxStreams := int64(64)
	if service == ProbeService {
		maxStreams = 1
	}
	return &quic.Config{
		HandshakeIdleTimeout:           5 * time.Second,
		KeepAlivePeriod:                15 * time.Second,
		MaxIdleTimeout:                 60 * time.Second,
		MaxIncomingStreams:             maxStreams,
		MaxIncomingUniStreams:          -1,
		InitialStreamReceiveWindow:     256 << 10,
		MaxStreamReceiveWindow:         2 << 20,
		InitialConnectionReceiveWindow: 512 << 10,
		MaxConnectionReceiveWindow:     4 << 20,
	}
}

// watchTrustEpoch periodically verifies that peer remains trusted for service
// at the pinned epoch, invoking onInvalidate immediately on revocation or
// epoch drift so persistent QUIC sessions cannot survive trust changes.
func (m *Manager) watchTrustEpoch(ctx context.Context, peer network.NodeID, service network.ServiceID, epoch uint64, interval time.Duration, onInvalidate func()) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r, err := m.authorize(ctx, peer, service)
			if err != nil || r.Epoch != epoch {
				if onInvalidate != nil {
					onInvalidate()
				}
				return
			}
		}
	}
}

type quicStreamConn struct {
	*quic.Stream
	conn    *quic.Conn
	once    sync.Once
	release func()
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
func (c *quicStreamConn) CloseWrite() error    { return c.Stream.Close() }
func (c *quicStreamConn) Close() error {
	c.once.Do(func() {
		c.conn.CloseWithError(0, "")
		if c.release != nil {
			c.release()
		}
	})
	return nil
}

var _ net.Conn = (*quicStreamConn)(nil)

type QUICTransport struct{ Manager *Manager }

func (q QUICTransport) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if q.Manager == nil || c.Source != q.Manager.NodeID() || !quicBusinessService(c.Service) || c.Transport != "quic" || c.Mode != network.QUICEndpoint {
		return nil, none, network.ErrPathMode
	}
	a, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().IsLinkLocalUnicast() || a.Addr().Zone() != "" || network.IsFakeIP(a.Addr()) {
		return nil, none, network.ErrPath
	}
	trust, e := q.Manager.authorize(ctx, c.Target, c.Service)
	if e != nil {
		return nil, none, e
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	conn, e := q.Manager.dialQUICService(deadline, a, c.Service, q.Manager.quicTLSService(deadline, c.Target, false, c.Service), quicServiceConfig(c.Service))
	if e != nil {
		return nil, none, classifyQUICDial(ctx, e)
	}
	stream, e := conn.OpenStreamSync(deadline)
	if e != nil {
		conn.CloseWithError(0, "")
		return nil, none, e
	}
	var release func()
	if c.Service != ProbeService && c.Service != ClipboardTextService && c.Service != ClipboardBulkService {
		watchCtx, stopWatch := context.WithCancel(context.Background())
		release = stopWatch
		go q.Manager.watchTrustEpoch(watchCtx, c.Target, c.Service, trust.Epoch, 5*time.Second, func() {
			_ = conn.CloseWithError(0, "trust_epoch_changed")
		})
	}
	raw := &quicStreamConn{Stream: stream, conn: conn, release: release}
	now := time.Now()
	return raw, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "actual authenticated QUIC UDP stream"}, nil
}

type QUICProbeListener struct {
	manager   *Manager
	service   network.ServiceID
	listener  *quic.Listener
	transport *quic.Transport
	socket    *net.UDPConn
	demux     *UDPDemuxConn
	once      sync.Once
}

func (m *Manager) ListenQUICProbe(ctx context.Context, addr netip.AddrPort) (*QUICProbeListener, error) {
	return m.ListenQUICService(ctx, addr, ProbeService)
}
func (m *Manager) ListenQUICService(ctx context.Context, addr netip.AddrPort, service network.ServiceID) (*QUICProbeListener, error) {
	if !quicBusinessService(service) {
		return nil, network.ErrService
	}

	if !addr.IsValid() || addr.Addr().Is4In6() || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().IsLinkLocalUnicast() || addr.Addr().Zone() != "" || network.IsFakeIP(addr.Addr()) {
		return nil, network.ErrPath
	}
	socket, e := listenQUICSocket(ctx, addr)
	if e != nil {
		return nil, e
	}
	demux := NewUDPDemuxConn(socket)
	tr := &quic.Transport{Conn: demux, VerifySourceAddress: func(net.Addr) bool { return true }}
	l, e := tr.Listen(m.quicTLSService(ctx, "", true, service), quicServiceConfig(service))
	if e != nil {
		tr.Close()
		demux.Close()
		return nil, e
	}
	result := &QUICProbeListener{manager: m, service: service, listener: l, transport: tr, socket: socket, demux: demux}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		l.Close()
		tr.Close()
		demux.Close()
		return nil, net.ErrClosed
	}
	if m.quicListeners == nil {
		m.quicListeners = make(map[*QUICProbeListener]bool)
	}
	m.quicListeners[result] = true
	m.mu.Unlock()
	return result, nil
}
func (l *QUICProbeListener) Addr() net.Addr { return l.listener.Addr() }
func (l *QUICProbeListener) Close() error {
	l.once.Do(func() {
		l.manager.mu.Lock()
		delete(l.manager.quicListeners, l)
		l.manager.mu.Unlock()
		l.listener.Close()
		l.transport.Close()
		l.demux.Close()
	})
	return nil
}
func (m *Manager) ServeQUICProbe(ctx context.Context, l *QUICProbeListener) error {
	if l == nil || l.service != ProbeService {
		return network.ErrService
	}
	return m.ServeQUICService(ctx, l, func(ctx context.Context, ch *Channel) error {
		if e := ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return e
		}
		var challenge [32]byte
		if _, e := io.ReadFull(ch, challenge[:]); e != nil {
			return e
		}
		_, e := ch.Write(challenge[:])
		return e
	})
}
func (m *Manager) ServeQUICService(ctx context.Context, l *QUICProbeListener, handle func(context.Context, *Channel) error) error {
	if l == nil || handle == nil || !quicBusinessService(l.service) {
		return network.ErrService
	}

	if l == nil {
		return network.ErrPath
	}
	life, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	stop := context.AfterFunc(life, func() { l.Close() })
	defer func() { cancel(); stop(); l.Close(); wg.Wait() }()
	for {
		conn, e := l.listener.Accept(life)
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.CloseWithError(1, "capacity")
			continue
		}
		wg.Add(1)
		go func(conn *quic.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			defer conn.CloseWithError(0, "")
			stop := context.AfterFunc(life, func() { conn.CloseWithError(0, "") })
			defer stop()
			if l.service == ClipboardBulkService && (conn.ConnectionState().TLS.NegotiatedProtocol == bulkMuxALPN || supportsBulkHealth(conn)) {
				m.serveBulkMux(life, conn, handle)
				return
			}
			attempt, cancel := context.WithTimeout(life, 15*time.Second)
			defer cancel()
			stream, e := conn.AcceptStream(attempt)
			if e != nil {
				return
			}
			raw := &quicStreamConn{Stream: stream, conn: conn}
			defer raw.Close()
			ch, e := m.Accept(attempt, raw, l.service)
			if e != nil {
				return
			}
			defer ch.Close()
			cs := conn.ConnectionState().TLS
			if len(cs.PeerCertificates) != 1 {
				return
			}
			key, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok {
				return
			}
			id, e := network.DeriveNodeID(key)
			if e != nil || ch.Peer() != id {
				return
			}
			// Keep the handshake budget short. Only an authenticated bulk
			// channel receives a separate bounded application budget; persistent
			// services run for the session lifetime guarded by trust-epoch polling.
			serviceCtx := attempt
			if l.service == ClipboardBulkService {
				var finish context.CancelFunc
				serviceCtx, finish = context.WithTimeout(life, 120*time.Second)
				defer finish()
			} else if l.service != ProbeService && l.service != ClipboardTextService {
				var finish context.CancelFunc
				serviceCtx, finish = context.WithCancel(life)
				defer finish()
				go m.watchTrustEpoch(serviceCtx, ch.Peer(), l.service, ch.Epoch(), 5*time.Second, func() {
					finish()
					_ = ch.Close()
					_ = conn.CloseWithError(0, "trust_epoch_changed")
				})
			}
			if e = handle(serviceCtx, ch); e != nil {
				return
			}
			// Wait for peer to consume response and close, instead of closing QUIC
			// immediately and potentially discarding queued stream data.
			if e = ch.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
				return
			}
			var unused [1]byte
			_, _ = ch.Read(unused[:])
		}(conn)
	}
}

// Called exclusively on the non-early QUIC dial, before a connection is
// returned. quic-go uses IdleTimeoutError for no handshake traffic and
// HandshakeTimeoutError for the overall handshake budget. TLS alerts,
// identity failures, stream errors and cancellation are terminal.
func classifyQUICDial(ctx context.Context, err error) error {
	var timeout *quic.HandshakeTimeoutError
	var idle *quic.IdleTimeoutError
	if ctx.Err() == nil && !transportAccessDenied(err) && (errors.As(err, &timeout) || errors.As(err, &idle)) {
		return &pathUnavailable{cause: err}
	}
	return err
}

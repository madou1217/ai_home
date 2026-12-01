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

func (m *Manager) quicTLSConfig(ctx context.Context, target network.NodeID, server bool, service network.ServiceID, mux bool) *tls.Config {

	alpn := quicALPN
	if service == ClipboardBulkService {
		alpn = "aih-fabric-quic-clipboard-bulk/1"
	} else if service == ClipboardTextService {
		alpn = "aih-fabric-quic-clipboard-text/1"
	}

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
	cfg := quicConfig()
	if service == ClipboardBulkService {
		cfg.KeepAlivePeriod = 5 * time.Second
	}
	return cfg
}

type quicStreamConn struct {
	*quic.Stream
	conn    *quic.Conn
	once    sync.Once
	release func()
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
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
	if e != nil || a.Port() == 0 || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().IsLinkLocalUnicast() || a.Addr().Zone() != "" {
		return nil, none, network.ErrPath
	}
	if _, e = q.Manager.authorize(ctx, c.Target, c.Service); e != nil {
		return nil, none, e
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	conn, e := quic.DialAddr(deadline, a.String(), q.Manager.quicTLSService(deadline, c.Target, false, c.Service), quicServiceConfig(c.Service))
	if e != nil {
		return nil, none, classifyQUICDial(ctx, e)
	}
	stream, e := conn.OpenStreamSync(deadline)
	if e != nil {
		conn.CloseWithError(0, "")
		return nil, none, e
	}
	raw := &quicStreamConn{Stream: stream, conn: conn}
	now := time.Now()
	return raw, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "actual authenticated QUIC UDP stream"}, nil
}

type QUICProbeListener struct {
	service   network.ServiceID
	listener  *quic.Listener
	transport *quic.Transport
	socket    *net.UDPConn
	once      sync.Once
}

func (m *Manager) ListenQUICProbe(ctx context.Context, addr netip.AddrPort) (*QUICProbeListener, error) {
	return m.ListenQUICService(ctx, addr, ProbeService)
}
func (m *Manager) ListenQUICService(ctx context.Context, addr netip.AddrPort, service network.ServiceID) (*QUICProbeListener, error) {
	if !quicBusinessService(service) {
		return nil, network.ErrService
	}

	if !addr.IsValid() || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().Zone() != "" {
		return nil, network.ErrPath
	}
	socket, e := net.ListenUDP("udp", net.UDPAddrFromAddrPort(addr))
	if e != nil {
		return nil, e
	}
	tr := &quic.Transport{Conn: socket, VerifySourceAddress: func(net.Addr) bool { return true }}
	l, e := tr.Listen(m.quicTLSService(ctx, "", true, service), quicServiceConfig(service))
	if e != nil {
		tr.Close()
		socket.Close()
		return nil, e
	}
	return &QUICProbeListener{service: service, listener: l, transport: tr, socket: socket}, nil
}
func (l *QUICProbeListener) Addr() net.Addr { return l.listener.Addr() }
func (l *QUICProbeListener) Close() error {
	l.once.Do(func() { l.listener.Close(); l.transport.Close(); l.socket.Close() })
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
			// channel receives a separate bounded application budget.
			serviceCtx := attempt
			if l.service == ClipboardBulkService {
				var finish context.CancelFunc
				serviceCtx, finish = context.WithTimeout(life, 120*time.Second)
				defer finish()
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

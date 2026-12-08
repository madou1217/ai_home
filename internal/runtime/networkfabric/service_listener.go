package networkfabric

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

type peerContextKey struct{}

// PeerContext carries verified Fabric peer identity and transport mode into
// service handlers and HTTP servers via context.Context.
type PeerContext struct {
	NodeID    network.NodeID
	Epoch     uint64
	PathMode  network.Mode
	ServiceID network.ServiceID
}

// WithPeerContext attaches verified Fabric peer metadata to ctx.
func WithPeerContext(ctx context.Context, info PeerContext) context.Context {
	return context.WithValue(ctx, peerContextKey{}, info)
}

// PeerContextFrom extracts verified Fabric peer metadata from ctx.
func PeerContextFrom(ctx context.Context) (PeerContext, bool) {
	if ctx == nil {
		return PeerContext{}, false
	}
	v, ok := ctx.Value(peerContextKey{}).(PeerContext)
	return v, ok
}

// chanListener adapts accepted Fabric *Channel streams into a standard
// net.Listener (for http.Server, WebSocket hubs, gRPC, etc.) and injects
// PeerContext via HTTPConnContext.
type chanListener struct {
	addr    net.Addr
	service network.ServiceID
	conns   chan *Channel
	closed  chan struct{}
	once    sync.Once
}

type fabricListenerAddr string

func (a fabricListenerAddr) Network() string { return "aih-fabric" }
func (a fabricListenerAddr) String() string  { return string(a) }

func newChanListener(service network.ServiceID, addr net.Addr, capacity int) *chanListener {
	if capacity <= 0 {
		capacity = 64
	}
	if addr == nil {
		addr = fabricListenerAddr("fabric://" + string(service))
	}
	return &chanListener{
		addr:    addr,
		service: service,
		conns:   make(chan *Channel, capacity),
		closed:  make(chan struct{}),
	}
}

func (l *chanListener) enqueue(ch *Channel) bool {
	select {
	case <-l.closed:
		return false
	default:
	}
	select {
	case l.conns <- ch:
		return true
	case <-l.closed:
		return false
	default:
		return false
	}
}

// Accept implements net.Listener.
func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case ch := <-l.conns:
		return ch, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// AcceptChannel returns the accepted *Channel along with its PeerContext.
func (l *chanListener) AcceptChannel(ctx context.Context) (*Channel, PeerContext, error) {
	select {
	case ch := <-l.conns:
		return ch, PeerContext{
			NodeID:    ch.Peer(),
			Epoch:     ch.Epoch(),
			PathMode:  ch.Mode(),
			ServiceID: ch.Service(),
		}, nil
	case <-l.closed:
		return nil, PeerContext{}, net.ErrClosed
	case <-ctx.Done():
		return nil, PeerContext{}, ctx.Err()
	}
}

// Close implements net.Listener and drains unaccepted queued channels.
func (l *chanListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
		for {
			select {
			case ch := <-l.conns:
				_ = ch.Close()
			default:
				return
			}
		}
	})
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

// HTTPConnContext is an http.Server.ConnContext hook that injects the verified
// Fabric PeerContext (NodeID, Epoch, PathMode, ServiceID) into every request's
// context.Context when serving over chanListener.
func HTTPConnContext(ctx context.Context, c net.Conn) context.Context {
	if ch, ok := c.(*Channel); ok && ch != nil {
		return WithPeerContext(ctx, PeerContext{
			NodeID:    ch.Peer(),
			Epoch:     ch.Epoch(),
			PathMode:  ch.Mode(),
			ServiceID: ch.Service(),
		})
	}
	return ctx
}

// ServiceHandler handles one authenticated Fabric channel for a registered service.
type ServiceHandler func(ctx context.Context, ch *Channel) error

type registeredService struct {
	listener *chanListener
	handler  ServiceHandler
}

// ServiceListener is the unified ALPN-dispatched TCP + QUIC Fabric listener
// (C12). A single TCP socket and/or single UDP/QUIC socket demultiplexes
// incoming connections across all registered application services based on
// negotiated ALPN, enforcing peer Ed25519 identity pinning and service trust.
type ServiceListener struct {
	manager  *Manager
	mu       sync.RWMutex
	services map[network.ServiceID]*registeredService
}

// NewServiceListener constructs a unified ALPN-dispatched listener for manager.
func NewServiceListener(manager *Manager) (*ServiceListener, error) {
	if manager == nil {
		return nil, network.ErrIdentity
	}
	return &ServiceListener{
		manager:  manager,
		services: make(map[network.ServiceID]*registeredService),
	}, nil
}

// RegisterService registers service and returns a net.Listener (backed by
// chanListener) suitable for http.Server.Serve or custom accept loops.
func (s *ServiceListener) RegisterService(service network.ServiceID) (net.Listener, error) {
	if !network.ValidServiceID(service) {
		return nil, network.ErrService
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.services[service]; exists {
		return nil, network.ErrService
	}
	ln := newChanListener(service, nil, 64)
	s.services[service] = &registeredService{listener: ln}
	return ln, nil
}

// HandleService registers an inline callback handler for service.
func (s *ServiceListener) HandleService(service network.ServiceID, handler ServiceHandler) error {
	if !network.ValidServiceID(service) || handler == nil {
		return network.ErrService
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.services[service]; exists {
		return network.ErrService
	}
	s.services[service] = &registeredService{handler: handler}
	return nil
}

// Close closes all registered chanListeners.
func (s *ServiceListener) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.services {
		if entry.listener != nil {
			_ = entry.listener.Close()
		}
	}
	return nil
}

func (s *ServiceListener) allowedServicesSnapshot() map[network.ServiceID]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[network.ServiceID]bool, len(s.services))
	for svc := range s.services {
		out[svc] = true
	}
	return out
}

func (s *ServiceListener) lookup(service network.ServiceID) (*registeredService, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.services[service]
	return entry, ok
}

func (s *ServiceListener) dispatch(ctx context.Context, ch *Channel, mode network.Mode, transport, evidence string) {
	ch.setPathMetadata("", mode, transport, evidence)
	entry, ok := s.lookup(ch.Service())
	if !ok {
		_ = ch.Close()
		return
	}
	if entry.listener != nil {
		if !entry.listener.enqueue(ch) {
			_ = ch.Close()
		}
		return
	}
	peerCtx := WithPeerContext(ctx, PeerContext{
		NodeID:    ch.Peer(),
		Epoch:     ch.Epoch(),
		PathMode:  mode,
		ServiceID: ch.Service(),
	})
	defer ch.Close()
	if err := entry.handler(peerCtx, ch); err == nil && transport == "quic" {
		// Flush TLS close_notify + QUIC stream FIN and wait briefly for the peer
		// to consume the final response frame instead of sending RESET_STREAM.
		_ = ch.CloseWrite()
		if ch.SetReadDeadline(time.Now().Add(2*time.Second)) == nil {
			var unused [1]byte
			_, _ = ch.Read(unused[:])
		}
	}
}

// ServeTCP accepts incoming TCP connections, dispatches by Fabric ALPN
// ("aih-fabric/1/<service>"), verifies peer mTLS + trust, and routes each
// authenticated Channel to its registered listener or handler.
func (s *ServiceListener) ServeTCP(ctx context.Context, l net.Listener) error {
	if s == nil || l == nil {
		return network.ErrPath
	}
	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, func() { _ = l.Close() })
	var wg sync.WaitGroup
	slots := make(chan struct{}, 64)
	defer func() { cancel(); stop(); _ = l.Close(); wg.Wait() }()

	for {
		raw, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = raw.Close()
			continue
		}
		wg.Add(1)
		go func(conn net.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			allowed := s.allowedServicesSnapshot()
			ch, err := s.manager.acceptDispatched(life, conn, allowed)
			if err != nil {
				_ = conn.Close()
				return
			}
			s.dispatch(life, ch, network.TCP, "tcp", "ALPN-dispatched Fabric TCP mTLS listener")
		}(raw)
	}
}

// ServeQUIC accepts incoming QUIC connections on socket (which may be a
// *net.UDPConn or *UDPDemuxConn), dispatches by QUIC ALPN
// ("aih-fabric-quic/1/<service>" plus legacy service ALPNs), enforces outer +
// inner Fabric mTLS identity binding and periodic trust-epoch checks, and
// routes every stream to its registered service listener or handler.
func (s *ServiceListener) ServeQUIC(ctx context.Context, socket net.PacketConn) error {
	if s == nil || socket == nil {
		return network.ErrPath
	}
	tr := &quic.Transport{
		Conn:                socket,
		VerifySourceAddress: func(net.Addr) bool { return true },
	}
	defer tr.Close()

	baseTLS := &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{s.manager.cert},
		ClientAuth:             tls.RequireAnyClientCert,
		SessionTicketsDisabled: true,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			allowed := s.allowedServicesSnapshot()
			for _, proto := range hello.SupportedProtos {
				if svc, ok := serviceFromQUICALPN(proto); ok && allowed[svc] {
					return s.manager.quicTLSService(ctx, "", true, svc), nil
				}
			}
			return nil, network.ErrService
		},
	}

	listener, err := tr.Listen(baseTLS, quicSessionConfig(""))
	if err != nil {
		return err
	}
	defer listener.Close()

	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, func() { _ = listener.Close() })
	var wg sync.WaitGroup
	slots := make(chan struct{}, 64)
	defer func() { cancel(); stop(); _ = listener.Close(); wg.Wait() }()

	for {
		conn, err := listener.Accept(life)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = conn.CloseWithError(1, "capacity")
			continue
		}
		wg.Add(1)
		go func(qconn *quic.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			defer qconn.CloseWithError(0, "")
			s.serveQUICConn(life, qconn)
		}(conn)
	}
}

func (s *ServiceListener) serveQUICConn(ctx context.Context, conn *quic.Conn) {
	cs := conn.ConnectionState().TLS
	svc, ok := serviceFromQUICALPN(cs.NegotiatedProtocol)
	if !ok || len(cs.PeerCertificates) != 1 {
		return
	}
	key, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return
	}
	peerID, err := network.DeriveNodeID(key)
	if err != nil {
		return
	}
	trust, err := s.manager.authorize(ctx, peerID, svc)
	if err != nil || !key.Equal(trust.Key) {
		return
	}

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopConn := context.AfterFunc(connCtx, func() { _ = conn.CloseWithError(0, "") })
	defer stopConn()

	// Periodic trust-epoch check terminates persistent QUIC sessions promptly on revocation.
	go s.manager.watchTrustEpoch(connCtx, peerID, svc, trust.Epoch, 5*time.Second, func() {
		cancel()
		_ = conn.CloseWithError(0, "trust_epoch_changed")
	})

	var streamWG sync.WaitGroup
	defer streamWG.Wait()
	for {
		stream, err := conn.AcceptStream(connCtx)
		if err != nil {
			return
		}
		streamWG.Add(1)
		go func(st *quic.Stream) {
			defer streamWG.Done()
			raw := &muxStreamConn{Stream: st, conn: conn}
			acceptCtx, acceptCancel := context.WithTimeout(connCtx, 10*time.Second)
			ch, err := s.manager.Accept(acceptCtx, raw, svc)
			acceptCancel()
			if err != nil {
				_ = raw.Close()
				return
			}
			if ch.Peer() != peerID || ch.Epoch() != trust.Epoch {
				_ = ch.Close()
				return
			}
			s.dispatch(connCtx, ch, network.QUICEndpoint, "quic", "ALPN-dispatched Fabric QUIC mTLS listener")
		}(stream)
	}
}

func serviceFromQUICALPN(alpn string) (network.ServiceID, bool) {
	switch alpn {
	case quicALPN:
		return ProbeService, true
	case "aih-fabric-quic-clipboard-text/1":
		return ClipboardTextService, true
	case "aih-fabric-quic-clipboard-bulk/1":
		return ClipboardBulkService, true
	}
	if strings.HasPrefix(alpn, "aih-fabric-quic/1/") {
		svc := network.ServiceID(strings.TrimPrefix(alpn, "aih-fabric-quic/1/"))
		if network.ValidServiceID(svc) {
			return svc, true
		}
	}
	return "", false
}

var _ net.Listener = (*chanListener)(nil)

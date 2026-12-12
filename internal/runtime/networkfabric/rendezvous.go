package networkfabric

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

const RendezvousService network.ServiceID = "fabric-rendezvous"
const rendezvousWait = 20 * time.Second

var rendezvousRejected = errors.New("fabric_rendezvous_rejected")
var rendezvousFakeIPv4Prefix = netip.MustParsePrefix("198.18.0.0/15")
var rendezvousFakeIPv6Prefixes = []netip.Prefix{
	netip.MustParsePrefix("fc00::/18"),
	netip.MustParsePrefix("fdfe:dcba:9876::/48"),
}
var ErrRendezvousFakeIP = errors.New("fabric_rendezvous_proxy_fake_ip: endpoint is in a synthetic Fake-IP range; use a verified physical numeric address")

type RendezvousListener struct {
	tcp  net.Listener
	udp  *net.UDPConn
	once sync.Once
}

func OpenRendezvous(addr netip.AddrPort) (*RendezvousListener, error) {
	if !addr.IsValid() {
		return nil, network.ErrPath
	}
	if err := ValidateRendezvousIP(addr.Addr()); err != nil {
		return nil, err
	}
	addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
	tcpNetwork, udpNetwork := "tcp4", "udp4"
	if addr.Addr().Is6() {
		tcpNetwork, udpNetwork = "tcp6", "udp6"
	}
	tcp, e := net.Listen(tcpNetwork, addr.String())
	if e != nil {
		return nil, e
	}
	actual, e := netip.ParseAddrPort(tcp.Addr().String())
	if e != nil {
		tcp.Close()
		return nil, e
	}
	udp, e := net.ListenUDP(udpNetwork, net.UDPAddrFromAddrPort(actual))
	if e != nil {
		tcp.Close()
		return nil, e
	}
	return &RendezvousListener{tcp: tcp, udp: udp}, nil
}
func (l *RendezvousListener) Addr() net.Addr { return l.tcp.Addr() }
func (l *RendezvousListener) Close() error {
	l.once.Do(func() { l.tcp.Close(); l.udp.Close() })
	return nil
}

// ValidateRendezvousIP rejects addresses that cannot be used as a physical
// rendezvous endpoint. In particular, known synthetic Fake-IPv4/IPv6 ranges
// (198.18.0.0/15, fc00::/18, fdfe:dcba:9876::/48, 2001:db8::/32) are rejected
// fail-closed so rendezvous traffic never silently enters a proxy tunnel.
func ValidateRendezvousIP(a netip.Addr) error {
	if a.IsValid() && network.IsFakeIP(a) {
		return ErrRendezvousFakeIP
	}
	if !usableRendezvousIP(a) {
		return network.ErrPath
	}
	return nil
}

func usableRendezvousIP(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	if a.Is4() {
		return !rendezvousFakeIPv4Prefix.Contains(a) && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLinkLocalUnicast() && a != netip.MustParseAddr("255.255.255.255")
	}
	for _, pref := range rendezvousFakeIPv6Prefixes {
		if pref.Contains(a) {
			return false
		}
	}
	return a.Is6() && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLinkLocalUnicast()
}

type rendezvousWaiter struct {
	role     string
	observed netip.AddrPort
	result   chan netip.AddrPort
}
type rendezvousHub struct {
	mu      sync.Mutex
	tokens  map[[32]byte]chan netip.AddrPort
	waiting map[relayKey]*rendezvousWaiter
}

func (h *rendezvousHub) observe(l *net.UDPConn) error {
	var b [33]byte
	for {
		n, addr, e := l.ReadFromUDPAddrPort(b[:])
		if e != nil {
			return e
		}
		if n != 32 || addr.Port() == 0 || !usableRendezvousIP(addr.Addr()) {
			continue
		}
		var token [32]byte
		copy(token[:], b[:32])
		h.mu.Lock()
		ch, ok := h.tokens[token]
		if ok {
			delete(h.tokens, token)
			ch <- addr
		}
		h.mu.Unlock()
		// No UDP response: observation service is not a reflection amplifier.
	}
}
func (h *rendezvousHub) join(k relayKey, w *rendezvousWaiter) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	other, ok := h.waiting[k]
	if !ok {
		if len(h.waiting) >= 16 {
			return false, ErrCapacity
		}
		h.waiting[k] = w
		return false, nil
	}
	if other.role == w.role || other.observed == w.observed || other.observed.Addr().Unmap().Is4() != w.observed.Addr().Unmap().Is4() {
		return false, rendezvousRejected
	}
	delete(h.waiting, k)
	other.result <- w.observed
	w.result <- other.observed
	return true, nil
}
func (h *rendezvousHub) withdraw(k relayKey, w *rendezvousWaiter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiting[k] == w {
		delete(h.waiting, k)
	}
}

// IPv4 keeps the original fixed 12-byte frame for mixed-version compatibility.
// IPv6 uses an explicit v2 header: "AIHR", version 2, family 6, address size 16,
// reserved zero, followed by two (16-byte address, 2-byte port) endpoints.
const rendezvousIPv6WireVersion = 2

func rendezvousEndpointPairValid(own, peer netip.AddrPort) bool {
	own = netip.AddrPortFrom(own.Addr().Unmap(), own.Port())
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	return own.IsValid() && peer.IsValid() && own.Port() != 0 && peer.Port() != 0 && own != peer &&
		usableRendezvousIP(own.Addr()) && usableRendezvousIP(peer.Addr()) &&
		own.Addr().Is4() == peer.Addr().Is4()
}

func writeRendezvousFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func writeRendezvousEndpointV4(dst []byte, a netip.AddrPort) {
	v := a.Addr().As4()
	copy(dst[:4], v[:])
	binary.BigEndian.PutUint16(dst[4:6], a.Port())
}

func writeRendezvousEndpointV6(dst []byte, a netip.AddrPort) {
	v := a.Addr().As16()
	copy(dst[:16], v[:])
	binary.BigEndian.PutUint16(dst[16:18], a.Port())
}

func writeRendezvousEndpoints(w io.Writer, own, peer netip.AddrPort) error {
	own = netip.AddrPortFrom(own.Addr().Unmap(), own.Port())
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	if !rendezvousEndpointPairValid(own, peer) {
		return network.ErrEvidence
	}
	if own.Addr().Is4() {
		var b [12]byte
		writeRendezvousEndpointV4(b[:6], own)
		writeRendezvousEndpointV4(b[6:], peer)
		return writeRendezvousFull(w, b[:])
	}
	var b [48]byte
	// The zero IPv4 sentinel is invalid by the endpoint policy, so a legacy
	// IPv4 reader rejects this v2 frame without sacrificing a valid IPv4 address.
	copy(b[4:8], "AIHR")
	b[8], b[9], b[10], b[11] = rendezvousIPv6WireVersion, 6, 16, 0
	writeRendezvousEndpointV6(b[12:30], own)
	writeRendezvousEndpointV6(b[30:48], peer)
	return writeRendezvousFull(w, b[:])
}

func readRendezvousEndpoints(r io.Reader, family netip.Addr) (netip.AddrPort, netip.AddrPort, error) {
	family = family.Unmap()
	var own, peer netip.AddrPort
	if family.Is4() {
		var b [12]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return own, peer, err
		}
		var a, p [4]byte
		copy(a[:], b[:4])
		copy(p[:], b[6:10])
		own = netip.AddrPortFrom(netip.AddrFrom4(a), binary.BigEndian.Uint16(b[4:6]))
		peer = netip.AddrPortFrom(netip.AddrFrom4(p), binary.BigEndian.Uint16(b[10:12]))
	} else if family.Is6() {
		var header [12]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return own, peer, err
		}
		if header[0] != 0 || header[1] != 0 || header[2] != 0 || header[3] != 0 ||
			string(header[4:8]) != "AIHR" || header[8] != rendezvousIPv6WireVersion || header[9] != 6 || header[10] != 16 || header[11] != 0 {
			return own, peer, network.ErrEvidence
		}
		var b [36]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return own, peer, err
		}
		var a, p [16]byte
		copy(a[:], b[:16])
		copy(p[:], b[18:34])
		own = netip.AddrPortFrom(netip.AddrFrom16(a), binary.BigEndian.Uint16(b[16:18]))
		peer = netip.AddrPortFrom(netip.AddrFrom16(p), binary.BigEndian.Uint16(b[34:36]))
	} else {
		return own, peer, network.ErrEvidence
	}
	if !rendezvousEndpointPairValid(own, peer) || own.Addr().Is4() != family.Is4() {
		return netip.AddrPort{}, netip.AddrPort{}, network.ErrEvidence
	}
	return own, peer, nil
}

func (h *rendezvousHub) handle(ctx context.Context, m *Manager, raw net.Conn) {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	ch, e := m.Accept(ctx, raw, RendezvousService)
	if e != nil {
		return
	}
	defer ch.Close()
	if e = ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return
	}
	req, e := readRelayFrame(ch)
	if e != nil || !rendezvousBusinessService(req.Service) || req.Peer == ch.Peer() || req.Peer == m.NodeID() {
		return
	}
	if _, e = m.authorize(ctx, req.Peer, RendezvousService); e != nil {
		return
	}
	var token [32]byte
	if _, e = rand.Read(token[:]); e != nil {
		return
	}
	observed := make(chan netip.AddrPort, 1)
	h.mu.Lock()
	h.tokens[token] = observed
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.tokens, token); h.mu.Unlock() }()
	if n, e := ch.Write(token[:]); e != nil || n != len(token) {
		return
	}
	observationTimer := time.NewTimer(5 * time.Second)
	defer observationTimer.Stop()
	var addr netip.AddrPort
	select {
	case addr = <-observed:
	case <-ctx.Done():
		return
	case <-observationTimer.C:
		return
	}
	if _, e = m.authorize(ctx, ch.Peer(), RendezvousService); e != nil {
		return
	}
	if _, e = m.authorize(ctx, req.Peer, RendezvousService); e != nil {
		return
	}
	k := relayKey{source: ch.Peer(), target: req.Peer, service: req.Service}
	if req.Role == "accept" {
		k.source, k.target = k.target, k.source
	}
	w := &rendezvousWaiter{role: req.Role, observed: addr, result: make(chan netip.AddrPort, 1)}
	if _, e = h.join(k, w); e != nil {
		return
	}
	defer h.withdraw(k, w)
	timer := time.NewTimer(rendezvousWait)
	defer timer.Stop()
	var peer netip.AddrPort
	select {
	case peer = <-w.result:
	case <-timer.C:
		return
	case <-ctx.Done():
		return
	}
	if _, e = m.authorize(ctx, ch.Peer(), RendezvousService); e != nil {
		return
	}
	if _, e = m.authorize(ctx, req.Peer, RendezvousService); e != nil {
		return
	}
	if e = ch.SetWriteDeadline(time.Now().Add(3 * time.Second)); e != nil {
		return
	}
	if e = writeRendezvousEndpoints(ch, addr, peer); e != nil {
		return
	}
}

// ServeRendezvous matches admitted source/target roles and exchanges actual UDP
// source endpoints. It does not relay business bytes or answer UDP requests.
func (m *Manager) ServeRendezvous(ctx context.Context, l *RendezvousListener) error {
	if l == nil {
		return network.ErrPath
	}
	hub := &rendezvousHub{tokens: make(map[[32]byte]chan netip.AddrPort), waiting: make(map[relayKey]*rendezvousWaiter)}
	life, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 32)
	stop := context.AfterFunc(life, func() { l.Close() })
	observedErr := make(chan error, 1)
	go func() { observedErr <- hub.observe(l.udp); cancel() }()
	defer func() { cancel(); stop(); l.Close(); wg.Wait(); <-observedErr }()
	for {
		raw, e := l.tcp.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); defer func() { <-slots }(); hub.handle(life, m, raw) }()
	}
}

type RendezvousObservation struct{ Local, Observed, Peer netip.AddrPort }

func (m *Manager) rendezvous(ctx context.Context, coordinator, peer network.NodeID, endpoint string, local netip.Addr, role string, service network.ServiceID) (*net.UDPConn, RendezvousObservation, error) {
	var none RendezvousObservation
	if !rendezvousBusinessService(service) {
		return nil, none, network.ErrService
	}
	addr, e := netip.ParseAddrPort(endpoint)
	if e != nil {
		return nil, none, network.ErrPath
	}
	addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
	local = local.Unmap()
	if addr.Port() == 0 || coordinator == peer || coordinator == m.id {
		return nil, none, network.ErrPath
	}
	if err := ValidateRendezvousIP(addr.Addr()); err != nil {
		return nil, none, err
	}
	if err := ValidateRendezvousIP(local); err != nil {
		return nil, none, err
	}
	if addr.Addr().Is4() != local.Is4() {
		return nil, none, network.ErrPath
	}
	if _, e = m.authorize(ctx, peer, service); e != nil {
		return nil, none, e
	}
	if _, e = m.authorize(ctx, coordinator, RendezvousService); e != nil {
		return nil, none, e
	}
	udp, e := listenQUICSocket(ctx, netip.AddrPortFrom(local, 0))
	if e != nil {
		return nil, none, e
	}
	keep := false
	defer func() {
		if !keep {
			udp.Close()
		}
	}()
	raw, e := dialCoordinatorTCP(ctx, addr)
	if e != nil {
		return nil, none, e
	}
	ch, e := m.Dial(ctx, raw, coordinator, RendezvousService)
	if e != nil {
		return nil, none, e
	}
	defer ch.Close()
	stop := context.AfterFunc(ctx, func() { ch.Close(); udp.Close() })
	defer stop()
	if e = ch.SetDeadline(time.Now().Add(27 * time.Second)); e != nil {
		return nil, none, e
	}
	if e = relayFrame(ch, relayRequest{Role: role, Peer: peer, Service: service}); e != nil {
		return nil, none, e
	}
	var token [32]byte
	if _, e = io.ReadFull(ch, token[:]); e != nil {
		return nil, none, e
	}
	// The authenticated reply proves observation. Keep retransmitting only
	// while it is outstanding instead of imposing three sleeps on every path.
	stopToken, e := repeatRendezvousDatagram(ctx, udp, addr, token[:], 3, 60*time.Millisecond, time.Second)
	if e != nil {
		return nil, none, e
	}
	own, remote, e := readRendezvousEndpoints(ch, local)
	if err := stopToken(); err != nil {
		return nil, none, err
	}
	if e != nil {
		return nil, none, e
	}
	if remote == addr {
		return nil, none, network.ErrEvidence
	}
	if local.IsLoopback() != remote.Addr().IsLoopback() {
		return nil, none, network.ErrEvidence
	}
	if _, e = m.authorize(ctx, peer, service); e != nil {
		return nil, none, e
	}
	if ctx.Err() != nil {
		return nil, none, ctx.Err()
	}
	localAddr := udp.LocalAddr().(*net.UDPAddr).AddrPort()
	keep = true
	return udp, RendezvousObservation{Local: localAddr, Observed: own, Peer: remote}, nil
}

// Send from the exact socket that will carry QUIC. The initial write is
// required; retries cover packet loss but never establish identity. Join the
// retry loop before handing the socket to the next stage. Keep retry writes bounded by the handshake
// budget, then unconditionally clear that deadline before using the channel.
func repeatRendezvousDatagram(ctx context.Context, udp *net.UDPConn, peer netip.AddrPort, payload []byte, count int, interval, budget time.Duration) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(budget)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	if err := udp.SetWriteDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err := udp.WriteToUDPAddrPort(payload, peer); err != nil {
		return nil, err
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for i := 1; i < count; i++ {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-tick.C:
				if _, err := udp.WriteToUDPAddrPort(payload, peer); err != nil {
					return
				}
			}
		}
	}()
	return func() error {
		close(stop)
		<-done
		return udp.SetWriteDeadline(time.Time{})
	}, nil
}

type RendezvousTransport struct {
	Manager     *Manager
	Coordinator network.NodeID
	LocalIP     netip.Addr // local endpoint for the candidate's family (legacy field)
	LocalIPv6   netip.Addr // optional second local endpoint for dual-stack hosts
}

func (r RendezvousTransport) localFor(endpoint netip.Addr) netip.Addr {
	endpoint = endpoint.Unmap()
	for _, candidate := range []netip.Addr{r.LocalIP, r.LocalIPv6} {
		if candidate.IsValid() && candidate.Unmap().Is4() == endpoint.Is4() {
			return candidate.Unmap()
		}
	}
	return netip.Addr{}
}

func (r RendezvousTransport) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if r.Manager == nil || c.Source != r.Manager.NodeID() || !rendezvousBusinessService(c.Service) || c.Transport != "rendezvous" || c.Mode != network.QUICRendezvous {
		return nil, none, network.ErrPathMode
	}
	endpoint, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil {
		return nil, none, network.ErrPath
	}
	local := r.localFor(endpoint.Addr())
	if !local.IsValid() {
		return nil, none, network.ErrPath
	}
	udp, obs, e := r.Manager.rendezvous(ctx, r.Coordinator, c.Target, c.Endpoint, local, "dial", c.Service)
	if e != nil {
		return nil, none, e
	}
	demux := NewUDPDemuxConn(udp)
	tr := &quic.Transport{Conn: demux}
	release := func() { tr.Close(); demux.Close() }
	keep := false
	defer func() {
		if !keep {
			release()
		}
	}()
	stopPunch, e := repeatRendezvousDatagram(ctx, udp, obs.Peer, []byte("AIH-PUNCH/1"), 5, 100*time.Millisecond, 11*time.Second)
	if e != nil {
		return nil, none, e
	}
	attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, e := tr.Dial(attempt, net.UDPAddrFromAddrPort(obs.Peer), r.Manager.quicTLSService(ctx, c.Target, false, c.Service), quicServiceConfig(c.Service))
	stopErr := stopPunch()
	if e != nil {
		return nil, none, classifyQUICDial(ctx, e)
	}
	if stopErr != nil {
		conn.CloseWithError(0, "")
		return nil, none, stopErr
	}
	stream, e := conn.OpenStreamSync(attempt)
	if e != nil {
		conn.CloseWithError(0, "")
		return nil, none, e
	}
	if addr, ok := conn.RemoteAddr().(*net.UDPAddr); !ok || addr.AddrPort() != obs.Peer {
		conn.CloseWithError(0, "")
		return nil, none, network.ErrEvidence
	}
	keep = true
	now := time.Now()
	return &quicStreamConn{Stream: stream, conn: conn, release: release}, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "coordinator-observed UDP endpoints, same socket peer QUIC"}, nil
}

// Coordination only exchanges observed UDP endpoints. Business bytes travel
// directly between peers and retain both QUIC and inner Fabric authentication.
func rendezvousBusinessService(service network.ServiceID) bool {
	return service == ProbeService || service == ClipboardTextService || service == ClipboardBulkService
}

func (m *Manager) ReceiveRendezvousProbe(ctx context.Context, coordinator, source network.NodeID, endpoint string, local netip.Addr) error {
	return m.ReceiveRendezvousService(ctx, coordinator, source, endpoint, local, ProbeService, func(ctx context.Context, ch *Channel) error {
		if e := ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return e
		}
		var challenge [32]byte
		if _, e := io.ReadFull(ch, challenge[:]); e != nil {
			return e
		}
		if _, e := ch.Write(challenge[:]); e != nil {
			return e
		}
		if e := ch.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
			return e
		}
		var unused [1]byte
		_, _ = ch.Read(unused[:])
		return nil
	})
}

func (m *Manager) ReceiveRendezvousService(ctx context.Context, coordinator, source network.NodeID, endpoint string, local netip.Addr, service network.ServiceID, serve func(context.Context, *Channel) error) error {
	if !rendezvousBusinessService(service) || serve == nil {
		return network.ErrService
	}
	udp, obs, e := m.rendezvous(ctx, coordinator, source, endpoint, local, "accept", service)
	if e != nil {
		return e
	}
	defer udp.Close()
	stopPunch, e := repeatRendezvousDatagram(ctx, udp, obs.Peer, []byte("AIH-PUNCH/1"), 5, 100*time.Millisecond, 16*time.Second)
	if e != nil {
		return e
	}
	demux := NewUDPDemuxConn(udp)
	defer demux.Close()
	tr := &quic.Transport{Conn: demux, VerifySourceAddress: func(net.Addr) bool { return true }}
	defer tr.Close()
	attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	listener, e := tr.Listen(m.quicTLSService(ctx, source, true, service), quicServiceConfig(service))
	if e != nil {
		_ = stopPunch()
		return e
	}
	defer listener.Close()
	conn, e := listener.Accept(attempt)
	stopErr := stopPunch()
	if e != nil {
		return e
	}
	defer conn.CloseWithError(0, "")
	if stopErr != nil {
		return stopErr
	}
	if addr, ok := conn.RemoteAddr().(*net.UDPAddr); !ok || addr.AddrPort() != obs.Peer {
		return network.ErrEvidence
	}
	stream, e := conn.AcceptStream(attempt)
	if e != nil {
		return e
	}
	raw := &quicStreamConn{Stream: stream, conn: conn}
	defer raw.Close()
	ch, e := m.Accept(ctx, raw, service)
	if e != nil {
		return e
	}
	defer ch.Close()
	if ch.Peer() != source {
		return network.ErrIdentity
	}
	if e := serve(ctx, ch); e != nil {
		return e
	}
	ch.FinishResponse()
	return nil
}

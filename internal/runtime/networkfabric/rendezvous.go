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

type RendezvousListener struct {
	tcp  net.Listener
	udp  *net.UDPConn
	once sync.Once
}

func OpenRendezvous(addr netip.AddrPort) (*RendezvousListener, error) {
	if !addr.IsValid() || !addr.Addr().Is4() || !usableRendezvousIP(addr.Addr()) {
		return nil, network.ErrPath
	}
	tcp, e := net.Listen("tcp4", addr.String())
	if e != nil {
		return nil, e
	}
	actual, e := netip.ParseAddrPort(tcp.Addr().String())
	if e != nil {
		tcp.Close()
		return nil, e
	}
	udp, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(actual))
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
func usableRendezvousIP(a netip.Addr) bool {
	return a.Is4() && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLinkLocalUnicast() && a != netip.MustParseAddr("255.255.255.255")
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
	if other.role == w.role || other.observed == w.observed {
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
func addrBytes(dst []byte, a netip.AddrPort) {
	v := a.Addr().As4()
	copy(dst[:4], v[:])
	binary.BigEndian.PutUint16(dst[4:6], a.Port())
}
func bytesAddr(b []byte) netip.AddrPort {
	var a [4]byte
	copy(a[:], b[:4])
	return netip.AddrPortFrom(netip.AddrFrom4(a), binary.BigEndian.Uint16(b[4:6]))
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
	if e != nil || req.Service != ProbeService || req.Peer == ch.Peer() || req.Peer == m.NodeID() {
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
	var b [12]byte
	addrBytes(b[:6], addr)
	addrBytes(b[6:], peer)
	_, _ = ch.Write(b[:])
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

func (m *Manager) rendezvous(ctx context.Context, coordinator, peer network.NodeID, endpoint string, local netip.Addr, role string) (*net.UDPConn, RendezvousObservation, error) {
	var none RendezvousObservation
	addr, e := netip.ParseAddrPort(endpoint)
	if e != nil || addr.Port() == 0 || !usableRendezvousIP(addr.Addr()) || !usableRendezvousIP(local) || coordinator == peer || coordinator == m.id {
		return nil, none, network.ErrPath
	}
	if _, e = m.authorize(ctx, peer, ProbeService); e != nil {
		return nil, none, e
	}
	if _, e = m.authorize(ctx, coordinator, RendezvousService); e != nil {
		return nil, none, e
	}
	udp, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0)))
	if e != nil {
		return nil, none, e
	}
	keep := false
	defer func() {
		if !keep {
			udp.Close()
		}
	}()
	raw, e := (&net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IP(local.AsSlice())}}).DialContext(ctx, "tcp4", addr.String())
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
	if e = relayFrame(ch, relayRequest{Role: role, Peer: peer, Service: ProbeService}); e != nil {
		return nil, none, e
	}
	var token [32]byte
	if _, e = io.ReadFull(ch, token[:]); e != nil {
		return nil, none, e
	}
	if e = udp.SetWriteDeadline(time.Now().Add(time.Second)); e != nil {
		return nil, none, e
	}
	for i := 0; i < 3; i++ {
		if _, e = udp.WriteToUDPAddrPort(token[:], addr); e != nil {
			return nil, none, e
		}
		select {
		case <-ctx.Done():
			return nil, none, ctx.Err()
		case <-time.After(60 * time.Millisecond):
		}
	}
	var b [12]byte
	if _, e = io.ReadFull(ch, b[:]); e != nil {
		return nil, none, e
	}
	own, remote := bytesAddr(b[:6]), bytesAddr(b[6:])
	if own.Port() == 0 || remote.Port() == 0 || own == remote || !usableRendezvousIP(own.Addr()) || !usableRendezvousIP(remote.Addr()) || remote == addr {
		return nil, none, network.ErrEvidence
	}
	if local.IsLoopback() != remote.Addr().IsLoopback() {
		return nil, none, network.ErrEvidence
	}
	if _, e = m.authorize(ctx, peer, ProbeService); e != nil {
		return nil, none, e
	}
	if e = udp.SetWriteDeadline(time.Time{}); e != nil {
		return nil, none, e
	}
	if ctx.Err() != nil {
		return nil, none, ctx.Err()
	}
	localAddr := udp.LocalAddr().(*net.UDPAddr).AddrPort()
	keep = true
	return udp, RendezvousObservation{Local: localAddr, Observed: own, Peer: remote}, nil
}

// Open NAT mapping toward the peer, using the exact same socket that reported
// its observed endpoint. These packets are not identity or reachability proof.
func punch(ctx context.Context, udp *net.UDPConn, peer netip.AddrPort) error {
	if e := udp.SetWriteDeadline(time.Now().Add(2 * time.Second)); e != nil {
		return e
	}
	defer udp.SetWriteDeadline(time.Time{})
	for i := 0; i < 5; i++ {
		if _, e := udp.WriteToUDPAddrPort([]byte("AIH-PUNCH/1"), peer); e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

type RendezvousTransport struct {
	Manager     *Manager
	Coordinator network.NodeID
	LocalIP     netip.Addr
}

func (r RendezvousTransport) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if r.Manager == nil || c.Source != r.Manager.NodeID() || c.Service != ProbeService || c.Transport != "rendezvous" || c.Mode != network.QUICRendezvous {
		return nil, none, network.ErrPathMode
	}
	udp, obs, e := r.Manager.rendezvous(ctx, r.Coordinator, c.Target, c.Endpoint, r.LocalIP, "dial")
	if e != nil {
		return nil, none, e
	}
	tr := &quic.Transport{Conn: udp}
	release := func() { tr.Close(); udp.Close() }
	keep := false
	defer func() {
		if !keep {
			release()
		}
	}()
	if e = punch(ctx, udp, obs.Peer); e != nil {
		return nil, none, e
	}
	attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, e := tr.Dial(attempt, net.UDPAddrFromAddrPort(obs.Peer), r.Manager.quicTLS(attempt, c.Target, false), quicConfig())
	if e != nil {
		return nil, none, classifyQUICDial(ctx, e)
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
func (m *Manager) ReceiveRendezvousProbe(ctx context.Context, coordinator, source network.NodeID, endpoint string, local netip.Addr) error {
	udp, obs, e := m.rendezvous(ctx, coordinator, source, endpoint, local, "accept")
	if e != nil {
		return e
	}
	defer udp.Close()
	if e = punch(ctx, udp, obs.Peer); e != nil {
		return e
	}
	tr := &quic.Transport{Conn: udp, VerifySourceAddress: func(net.Addr) bool { return true }}
	defer tr.Close()
	attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	listener, e := tr.Listen(m.quicTLS(attempt, source, true), quicConfig())
	if e != nil {
		return e
	}
	defer listener.Close()
	conn, e := listener.Accept(attempt)
	if e != nil {
		return e
	}
	defer conn.CloseWithError(0, "")
	if addr, ok := conn.RemoteAddr().(*net.UDPAddr); !ok || addr.AddrPort() != obs.Peer {
		return network.ErrEvidence
	}
	stream, e := conn.AcceptStream(attempt)
	if e != nil {
		return e
	}
	raw := &quicStreamConn{Stream: stream, conn: conn}
	defer raw.Close()
	ch, e := m.Accept(attempt, raw, ProbeService)
	if e != nil {
		return e
	}
	defer ch.Close()
	if ch.Peer() != source {
		return network.ErrIdentity
	}
	if e = ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return e
	}
	var challenge [32]byte
	if _, e = io.ReadFull(ch, challenge[:]); e != nil {
		return e
	}
	if _, e = ch.Write(challenge[:]); e != nil {
		return e
	}
	if e = ch.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
		return e
	}
	var unused [1]byte
	_, _ = ch.Read(unused[:])
	return nil
}

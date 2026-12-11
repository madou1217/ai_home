package networkfabric

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// RelayService authorizes access to the rendezvous service, not to another
// node's business service. The relayed stream still requires inner Fabric TLS.
const RelayService network.ServiceID = "fabric-relay"
const ClipboardTextService network.ServiceID = "clipboard-text"

// RelayBulkSession is a distinct rendezvous wire label, not a new trust scope.
const RelayBulkSession network.ServiceID = "clipboard-bulk-session"

func RelayBusinessScope(s network.ServiceID) network.ServiceID {
	if s == RelayBulkSession {
		return ClipboardBulkService
	}
	return s
}

func relayBusinessService(s network.ServiceID) bool {
	if s == ProbeService || s == ClipboardTextService || s == ClipboardBulkService {
		return true
	}
	// Allow authorized application services over opaque mTLS relay while
	// excluding coordinator infrastructure control services.
	return network.ValidServiceID(s) && s != RelayService && s != RendezvousService && s != SignalingV3Service
}

const relayWait = 20 * time.Second
const relayDuration = 2 * time.Minute
const relayPersistentIdleTimeout = 5 * time.Minute

var errRelay = errors.New("fabric_relay_rejected")

// ErrRelayIdle is an authenticated coordinator response to an expired unmatched accept registration.
var ErrRelayIdle = errors.New("fabric_relay_idle")

type relayRequest struct {
	Role    string            `json:"role"`
	Peer    network.NodeID    `json:"peer"`
	Service network.ServiceID `json:"service"`
}
type relayKey struct {
	source, target network.NodeID
	service        network.ServiceID
}
type relayWaiter struct {
	ch      *Channel
	role    string
	matched chan *relayPair
}
type relayPair struct {
	manager        *Manager
	source, target *Channel
	service        network.ServiceID
	duration       time.Duration
	idleTimeout    time.Duration
	relayedBytes   atomic.Uint64
	done           chan struct{}
}
type relayHub struct {
	mu      sync.Mutex
	waiting map[relayKey]*relayWaiter
}

func relayFrame(w io.Writer, v relayRequest) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if len(b) > 512 {
		return errRelay
	}
	var size [2]byte
	binary.BigEndian.PutUint16(size[:], uint16(len(b)))
	n, e := io.WriteString(w, string(size[:])+string(b))
	if e == nil && n != len(b)+2 {
		return io.ErrShortWrite
	}
	return e
}
func readRelayFrame(r io.Reader) (relayRequest, error) {
	var v relayRequest
	var size [2]byte
	if _, e := io.ReadFull(r, size[:]); e != nil {
		return v, e
	}
	n := binary.BigEndian.Uint16(size[:])
	if n == 0 || n > 512 {
		return v, errRelay
	}
	b := make([]byte, n)
	if _, e := io.ReadFull(r, b); e != nil {
		return v, e
	}
	if e := json.Unmarshal(b, &v); e != nil {
		return v, e
	}
	if (v.Role != "dial" && v.Role != "accept") || (!relayBusinessService(v.Service) && v.Service != RelayBulkSession) {
		return v, errRelay
	}
	return v, nil
}
func (h *relayHub) join(m *Manager, key relayKey, w *relayWaiter) (*relayPair, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	other, ok := h.waiting[key]
	if !ok {
		if len(h.waiting) >= 16 {
			return nil, false, ErrCapacity
		}
		h.waiting[key] = w
		return nil, false, nil
	}
	if other.role == w.role {
		return nil, false, errRelay
	}
	delete(h.waiting, key)
	var duration, idleTimeout time.Duration
	switch key.service {
	case ProbeService:
		duration = relayDuration
	case RelayBulkSession:
		idleTimeout = 15 * time.Minute
	default:
		// Persistent services use an activity-refreshed idle timeout instead of
		// a hard 2m cutoff so long-lived streams survive while active.
		idleTimeout = relayPersistentIdleTimeout
	}
	p := &relayPair{
		manager:     m,
		source:      w.ch,
		target:      other.ch,
		service:     key.service,
		done:        make(chan struct{}),
		duration:    duration,
		idleTimeout: idleTimeout,
	}
	if w.role == "accept" {
		p.source, p.target = p.target, p.source
	}
	other.matched <- p
	return p, true, nil
}
func (h *relayHub) withdraw(key relayKey, w *relayWaiter) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiting[key] == w {
		delete(h.waiting, key)
		return true
	}
	return false
}
func (p *relayPair) bridge(ctx context.Context) {
	defer close(p.done)
	defer p.source.Close()
	defer p.target.Close()

	var initialDeadline time.Time
	if p.idleTimeout > 0 {
		initialDeadline = time.Now().Add(p.idleTimeout)
	} else {
		initialDeadline = time.Now().Add(p.duration)
	}
	for _, ch := range []*Channel{p.source, p.target} {
		if e := ch.SetDeadline(initialDeadline); e != nil {
			return
		}
		if _, e := ch.Write([]byte{1}); e != nil {
			return
		}
	}

	copyDir := func(dst, src *Channel) {
		buf := make([]byte, 32*1024)
		for {
			if p.idleTimeout > 0 {
				dl := time.Now().Add(p.idleTimeout)
				_ = src.SetReadDeadline(dl)
			}
			nr, rerr := src.Read(buf)
			if nr > 0 {
				if p.idleTimeout > 0 {
					dl := time.Now().Add(p.idleTimeout)
					_ = dst.SetWriteDeadline(dl)
				}
				nw, werr := dst.Write(buf[:nr])
				if nw > 0 {
					p.relayedBytes.Add(uint64(nw))
					if p.manager != nil {
						p.manager.relayBytes.Add(uint64(nw))
					}
				}
				if werr != nil || nw != nr {
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}

	// Only opaque inner TLS bytes cross the relay. No TCP destination address,
	// credentials, service invocation or plaintext application protocol.
	end := make(chan struct{}, 2)
	go func() { copyDir(p.source, p.target); end <- struct{}{} }()
	go func() { copyDir(p.target, p.source); end <- struct{}{} }()
	remaining := 2
	select {
	case <-ctx.Done():
	case <-end:
		remaining--
	}
	p.source.Close()
	p.target.Close()
	for i := 0; i < remaining; i++ {
		<-end
	}
}
func (h *relayHub) handle(ctx context.Context, m *Manager, raw net.Conn) {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	ch, e := m.Accept(ctx, raw, RelayService)
	if e != nil {
		return
	}
	defer ch.Close()
	if e = ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return
	}
	req, e := readRelayFrame(ch)
	if e != nil || req.Peer == ch.Peer() || req.Peer == m.NodeID() {
		return
	}
	// Both endpoints must be admitted by the coordinator, before matching.
	if _, e = m.authorize(ctx, req.Peer, RelayService); e != nil {
		return
	}
	key := relayKey{source: ch.Peer(), target: req.Peer, service: req.Service}
	if req.Role == "accept" {
		key.source, key.target = key.target, key.source
	}
	if e = ch.SetDeadline(time.Now().Add(relayWait + time.Second)); e != nil {
		return
	}
	w := &relayWaiter{ch: ch, role: req.Role, matched: make(chan *relayPair, 1)}
	p, owner, e := h.join(m, key, w)
	if e != nil {
		return
	}
	if owner {
		p.bridge(ctx)
		return
	}
	timer := time.NewTimer(relayWait)
	defer timer.Stop()
	select {
	case p = <-w.matched:
		select {
		case <-p.done:
		case <-ctx.Done():
			p.source.Close()
			p.target.Close()
			<-p.done
		}
	case <-timer.C:
		if h.withdraw(key, w) {
			// Only a still-unmatched accept gets an idle response; dial failures
			// remain terminal. Recheck authorization before signaling renewal.
			if w.role == "accept" {
				if _, e = m.authorize(ctx, ch.Peer(), RelayService); e == nil {
					if _, e = m.authorize(ctx, req.Peer, RelayService); e == nil {
						_ = ch.SetWriteDeadline(time.Now().Add(time.Second))
						_, _ = ch.Write([]byte{2})
					}
				}
			}
			return
		}
		// Matching won the race with expiry; do not close the matched stream.
		p = <-w.matched
		select {
		case <-p.done:
		case <-ctx.Done():
			p.source.Close()
			p.target.Close()
			<-p.done
		}
	case <-ctx.Done():
		h.withdraw(key, w)
	}
}

// ServeRelay is an explicitly operated coordinator for admitted nodes.
// It cannot open arbitrary host sockets and serves only the explicit probe, clipboard-text and clipboard-bulk protocol allowlist.
func (m *Manager) ServeRelay(ctx context.Context, l net.Listener) error {
	if l == nil {
		return network.ErrPath
	}
	hub := &relayHub{waiting: make(map[relayKey]*relayWaiter)}
	slots := make(chan struct{}, 32)
	var wg sync.WaitGroup
	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, func() { l.Close() })
	defer func() { cancel(); stop(); l.Close(); wg.Wait() }()
	for {
		raw, e := l.Accept()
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
func (m *Manager) openRelay(ctx context.Context, coordinator, peer network.NodeID, endpoint string, role string, service network.ServiceID) (*Channel, error) {
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil || a.Port() == 0 || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().IsLinkLocalUnicast() || a.Addr().Zone() != "" || network.IsFakeIP(a.Addr()) || coordinator == peer || coordinator == m.id {
		return nil, network.ErrPath
	}
	if !relayBusinessService(service) && service != RelayBulkSession {
		return nil, network.ErrService
	}
	if _, e = m.authorize(ctx, peer, RelayBusinessScope(service)); e != nil {
		return nil, e
	}
	if _, e = m.authorize(ctx, coordinator, RelayService); e != nil {
		return nil, e
	}
	raw, e := dialCoordinatorTCP(ctx, a)
	if e != nil {
		return nil, e
	}
	ch, e := m.Dial(ctx, raw, coordinator, RelayService)
	if e != nil {
		return nil, fmt.Errorf("relay-control-handshake: %w", e)
	}
	keep := false
	defer func() {
		if !keep {
			ch.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	deadline := time.Now().Add(relayWait + time.Second)
	if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
		deadline = t
	}
	if e = ch.SetDeadline(deadline); e != nil {
		return nil, e
	}
	if e = relayFrame(ch, relayRequest{Role: role, Peer: peer, Service: service}); e != nil {
		return nil, e
	}
	var ack [1]byte
	if _, e = io.ReadFull(ch, ack[:]); e != nil {
		return nil, fmt.Errorf("relay-pair-ack: %w", e)
	}
	if ack[0] == 2 && role == "accept" {
		return nil, ErrRelayIdle
	}
	if ack[0] != 1 {
		return nil, errRelay
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if e = ch.SetDeadline(time.Time{}); e != nil {
		return nil, e
	}
	keep = true
	return ch, nil
}

// RelayTransport is a single explicitly pinned coordinator. Its observation
// is peer-relay, never direct-p2p, regardless of the inner TLS peer.
type RelayTransport struct {
	Manager     *Manager
	Coordinator network.NodeID
}

func (r RelayTransport) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if r.Manager == nil || c.Source != r.Manager.NodeID() || (c.Transport != "relay" && c.Transport != "relay-session" && c.Transport != "relay-session-heartbeat" && c.Transport != "relay-session-idle") || c.Mode != network.PeerRelay || !relayBusinessService(c.Service) {
		return nil, none, network.ErrPathMode
	}
	wire := c.Service
	if c.Transport == "relay-session" || c.Transport == "relay-session-heartbeat" || c.Transport == "relay-session-idle" {
		if c.Service != ClipboardBulkService {
			return nil, none, network.ErrService
		}
		wire = RelayBulkSession
	}
	ch, e := r.Manager.openRelay(ctx, r.Coordinator, c.Target, c.Endpoint, "dial", wire)
	if e != nil {
		return nil, none, e
	}
	now := time.Now()
	return ch, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "authenticated coordinator paired opaque stream"}, nil
}

// ReceiveRelayProbe is a bounded outbound listener for one explicitly trusted
// source. It never publishes a host port or accepts arbitrary service requests.
func (m *Manager) ReceiveRelayProbe(ctx context.Context, coordinator, source network.NodeID, endpoint string) error {
	return m.ReceiveRelayService(ctx, coordinator, source, endpoint, ProbeService, func(ctx context.Context, ch *Channel) error {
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

// ReceiveRelayService admits one explicitly scoped peer and executes only
// the locally supplied service handler, after independent inner mTLS.
func (m *Manager) ReceiveRelayService(ctx context.Context, coordinator, source network.NodeID, endpoint string, service network.ServiceID, handle func(context.Context, *Channel) error) error {
	if (!relayBusinessService(service) && service != RelayBulkSession) || handle == nil {
		return network.ErrService
	}
	raw, e := m.openRelay(ctx, coordinator, source, endpoint, "accept", service)
	if e != nil {
		return e
	}
	defer raw.Close()
	ch, e := m.Accept(ctx, raw, RelayBusinessScope(service))
	if e != nil {
		return e
	}
	defer ch.Close()
	if ch.Peer() != source {
		return network.ErrIdentity
	}
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	if e := handle(ctx, ch); e != nil {
		return e
	}
	ch.FinishResponse()
	return nil
}

package networkfabric

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// SignalingV3Service authorizes framed JSON multi-candidate ICE/trickle
// signaling over Fabric mTLS for any authorized application service.
// Legacy v1/v2 rendezvous.go remains 100% backward-compatible.
const SignalingV3Service network.ServiceID = "fabric-rendezvous-v3"

const (
	signalingV3MaxFrameBytes = 32 * 1024
	signalingV3MatchWait     = 20 * time.Second
	signalingV3SessionTTL    = 60 * time.Second
	signalingV3MaxWaiting    = 32
)

var (
	errSignalingV3Rejected = errors.New("fabric_signaling_v3_rejected")
	errSignalingV3Frame    = errors.New("fabric_signaling_v3_invalid_frame")
)

type signalingV3Message struct {
	Type         string            `json:"type"` // "offer" | "match" | "trickle" | "done"
	Role         string            `json:"role,omitempty"`
	Peer         network.NodeID    `json:"peer,omitempty"`
	Service      network.ServiceID `json:"service,omitempty"`
	SessionNonce string            `json:"sessionNonce,omitempty"` // 32B hex
	TieBreaker   uint64            `json:"tieBreaker,omitempty"`
	Candidates   []ICECandidate    `json:"candidates,omitempty"`
}

func writeSignalingV3Frame(w io.Writer, msg signalingV3Message) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > signalingV3MaxFrameBytes {
		return errSignalingV3Frame
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	buf := make([]byte, 4+len(payload))
	copy(buf[:4], hdr[:])
	copy(buf[4:], payload)
	return writeRendezvousFull(w, buf)
}

func readSignalingV3Frame(r io.Reader) (signalingV3Message, error) {
	var msg signalingV3Message
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return msg, err
	}
	size := binary.BigEndian.Uint32(hdr[:])
	if size == 0 || size > signalingV3MaxFrameBytes {
		return msg, errSignalingV3Frame
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return msg, err
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return msg, errSignalingV3Frame
	}
	if len(msg.Candidates) > maxSignalingCandidates {
		return msg, errSignalingV3Frame
	}
	return msg, nil
}

func parseSessionNonceHex(raw string) ([32]byte, error) {
	var nonce [32]byte
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != 32 {
		return nonce, errSignalingV3Frame
	}
	copy(nonce[:], decoded)
	return nonce, nil
}

func validateSignalingCandidates(cands []ICECandidate, now time.Time) ([]ICECandidate, error) {
	if len(cands) > maxSignalingCandidates {
		return nil, errSignalingV3Frame
	}
	out := make([]ICECandidate, 0, len(cands))
	for _, c := range cands {
		c.Address = netip.AddrPortFrom(c.Address.Addr().Unmap(), c.Address.Port())
		if err := c.Validate(now); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func deriveCombinedSessionNonce(dialNonce, acceptNonce [32]byte) ([32]byte, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return [32]byte{}, err
	}
	h := sha256.New()
	h.Write([]byte("aih-fabric-signaling-v3-nonce:"))
	h.Write(dialNonce[:])
	h.Write(acceptNonce[:])
	h.Write(entropy[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

type signalingV3Waiter struct {
	ch         *Channel
	role       string
	nonce      [32]byte
	tieBreaker uint64
	candidates []ICECandidate
	matched    chan *signalingV3Pair
}

type signalingV3Pair struct {
	dial       *signalingV3Waiter
	accept     *signalingV3Waiter
	nonce      [32]byte
	done       chan struct{}
}

type signalingV3Hub struct {
	mu      sync.Mutex
	waiting map[relayKey]*signalingV3Waiter
}

func (h *signalingV3Hub) join(key relayKey, w *signalingV3Waiter) (*signalingV3Pair, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	other, ok := h.waiting[key]
	if !ok {
		if len(h.waiting) >= signalingV3MaxWaiting {
			return nil, false, ErrCapacity
		}
		h.waiting[key] = w
		return nil, false, nil
	}
	if other.role == w.role {
		return nil, false, errSignalingV3Rejected
	}
	delete(h.waiting, key)
	dialW, acceptW := w, other
	if w.role == "accept" {
		dialW, acceptW = other, w
	}
	combined, err := deriveCombinedSessionNonce(dialW.nonce, acceptW.nonce)
	if err != nil {
		return nil, false, err
	}
	pair := &signalingV3Pair{
		dial:   dialW,
		accept: acceptW,
		nonce:  combined,
		done:   make(chan struct{}),
	}
	other.matched <- pair
	return pair, true, nil
}

func (h *signalingV3Hub) withdraw(key relayKey, w *signalingV3Waiter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiting[key] == w {
		delete(h.waiting, key)
	}
}

func (p *signalingV3Pair) relayTrickle(ctx context.Context, m *Manager) {
	defer close(p.done)
	defer p.dial.ch.Close()
	defer p.accept.ch.Close()

	nonceHex := hex.EncodeToString(p.nonce[:])
	deadline := time.Now().Add(signalingV3SessionTTL)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = p.dial.ch.SetDeadline(deadline)
	_ = p.accept.ch.SetDeadline(deadline)

	if err := writeSignalingV3Frame(p.dial.ch, signalingV3Message{
		Type:         "match",
		SessionNonce: nonceHex,
		TieBreaker:   p.accept.tieBreaker,
		Candidates:   p.accept.candidates,
	}); err != nil {
		return
	}
	if err := writeSignalingV3Frame(p.accept.ch, signalingV3Message{
		Type:         "match",
		SessionNonce: nonceHex,
		TieBreaker:   p.dial.tieBreaker,
		Candidates:   p.dial.candidates,
	}); err != nil {
		return
	}

	// Forward bounded trickle candidate updates between matched peers.
	forward := func(src, dst *Channel) {
		forwarded := 0
		for {
			msg, err := readSignalingV3Frame(src)
			if err != nil {
				return
			}
			if _, authErr := m.authorize(ctx, src.Peer(), SignalingV3Service); authErr != nil {
				return
			}
			if _, authErr := m.authorize(ctx, dst.Peer(), SignalingV3Service); authErr != nil {
				return
			}
			switch msg.Type {
			case "trickle":
				valid, vErr := validateSignalingCandidates(msg.Candidates, time.Now())
				if vErr != nil {
					return
				}
				forwarded += len(valid)
				if forwarded > maxSignalingCandidates {
					return
				}
				if err := writeSignalingV3Frame(dst, signalingV3Message{
					Type:       "trickle",
					Candidates: valid,
				}); err != nil {
					return
				}
			case "done":
				_ = writeSignalingV3Frame(dst, signalingV3Message{Type: "done"})
				return
			default:
				return
			}
		}
	}

	done := make(chan struct{}, 2)
	go func() { forward(p.dial.ch, p.accept.ch); done <- struct{}{} }()
	go func() { forward(p.accept.ch, p.dial.ch); done <- struct{}{} }()
	remaining := 2
	select {
	case <-ctx.Done():
	case <-done:
		remaining--
	}
	_ = p.dial.ch.Close()
	_ = p.accept.ch.Close()
	for i := 0; i < remaining; i++ {
		<-done
	}
}

func (h *signalingV3Hub) handle(ctx context.Context, m *Manager, raw net.Conn) {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	ch, err := m.Accept(ctx, raw, SignalingV3Service)
	if err != nil {
		return
	}
	defer ch.Close()
	if err = ch.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		return
	}
	offer, err := readSignalingV3Frame(ch)
	if err != nil || offer.Type != "offer" || (offer.Role != "dial" && offer.Role != "accept") {
		return
	}
	if !network.ValidServiceID(offer.Service) || offer.Service == RelayService || offer.Service == RendezvousService || offer.Service == SignalingV3Service {
		return
	}
	if !network.ValidNodeID(offer.Peer) || offer.Peer == ch.Peer() || offer.Peer == m.NodeID() {
		return
	}
	nonce, err := parseSessionNonceHex(offer.SessionNonce)
	if err != nil {
		return
	}
	candidates, err := validateSignalingCandidates(offer.Candidates, time.Now())
	if err != nil {
		return
	}
	if _, err = m.authorize(ctx, offer.Peer, SignalingV3Service); err != nil {
		return
	}

	key := relayKey{source: ch.Peer(), target: offer.Peer, service: offer.Service}
	if offer.Role == "accept" {
		key.source, key.target = key.target, key.source
	}
	waiter := &signalingV3Waiter{
		ch:         ch,
		role:       offer.Role,
		nonce:      nonce,
		tieBreaker: offer.TieBreaker,
		candidates: candidates,
		matched:    make(chan *signalingV3Pair, 1),
	}
	pair, owner, err := h.join(key, waiter)
	if err != nil {
		return
	}
	if owner {
		pair.relayTrickle(ctx, m)
		return
	}
	timer := time.NewTimer(signalingV3MatchWait)
	defer timer.Stop()
	select {
	case pair = <-waiter.matched:
		select {
		case <-pair.done:
		case <-ctx.Done():
			_ = pair.dial.ch.Close()
			_ = pair.accept.ch.Close()
			<-pair.done
		}
	case <-timer.C:
		h.withdraw(key, waiter)
	case <-ctx.Done():
		h.withdraw(key, waiter)
	}
}

// ServeSignalingV3 runs a coordinator listener for fabric-rendezvous-v3 framed
// JSON signaling over Fabric mTLS supporting all authorized application services.
func (m *Manager) ServeSignalingV3(ctx context.Context, l net.Listener) error {
	if l == nil {
		return network.ErrPath
	}
	hub := &signalingV3Hub{waiting: make(map[relayKey]*signalingV3Waiter)}
	slots := make(chan struct{}, 32)
	var wg sync.WaitGroup
	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, func() { l.Close() })
	defer func() { cancel(); stop(); l.Close(); wg.Wait() }()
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
			raw.Close()
			continue
		}
		wg.Add(1)
		go func(conn net.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			hub.handle(life, m, conn)
		}(raw)
	}
}

// SignalingV3Session represents a matched fabric-rendezvous-v3 control session
// carrying the mutually-derived 32B SessionNonce, TieBreakers, initial peer
// candidates, and live trickle candidate exchange.
type SignalingV3Session struct {
	ch             *Channel
	sessionNonce   [32]byte
	tieBreaker     uint64
	peerTieBreaker uint64
	initialPeer    []ICECandidate
	writeMu        sync.Mutex
	once           sync.Once
}

func (s *SignalingV3Session) SessionNonce() [32]byte { return s.sessionNonce }
func (s *SignalingV3Session) TieBreaker() uint64     { return s.tieBreaker }
func (s *SignalingV3Session) PeerTieBreaker() uint64 { return s.peerTieBreaker }
func (s *SignalingV3Session) InitialPeerCandidates() []ICECandidate {
	return append([]ICECandidate(nil), s.initialPeer...)
}

// SendTrickle sends additional gathered ICE candidates to the matched peer.
func (s *SignalingV3Session) SendTrickle(ctx context.Context, candidates []ICECandidate) error {
	if s == nil || s.ch == nil {
		return net.ErrClosed
	}
	valid, err := validateSignalingCandidates(candidates, time.Now())
	if err != nil {
		return err
	}
	if len(valid) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if dl, ok := ctx.Deadline(); ok {
		_ = s.ch.SetWriteDeadline(dl)
	} else {
		_ = s.ch.SetWriteDeadline(time.Now().Add(5 * time.Second))
	}
	defer s.ch.SetWriteDeadline(time.Time{})
	return writeSignalingV3Frame(s.ch, signalingV3Message{
		Type:       "trickle",
		Candidates: valid,
	})
}

// RecvTrickle reads the next trickle candidate update from the peer. Returns
// io.EOF when the peer signals "done" or closes the control channel.
func (s *SignalingV3Session) RecvTrickle(ctx context.Context) ([]ICECandidate, error) {
	if s == nil || s.ch == nil {
		return nil, net.ErrClosed
	}
	stop := context.AfterFunc(ctx, func() { _ = s.ch.SetReadDeadline(time.Now()) })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = s.ch.SetReadDeadline(dl)
		defer s.ch.SetReadDeadline(time.Time{})
	}
	msg, err := readSignalingV3Frame(s.ch)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	switch msg.Type {
	case "trickle":
		return validateSignalingCandidates(msg.Candidates, time.Now())
	case "done":
		return nil, io.EOF
	default:
		return nil, errSignalingV3Frame
	}
}

// SendDone notifies the peer that candidate gathering/trickling is complete.
func (s *SignalingV3Session) SendDone() error {
	if s == nil || s.ch == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.ch.SetWriteDeadline(time.Now().Add(2 * time.Second))
	defer s.ch.SetWriteDeadline(time.Time{})
	return writeSignalingV3Frame(s.ch, signalingV3Message{Type: "done"})
}

func (s *SignalingV3Session) Close() error {
	if s == nil || s.ch == nil {
		return nil
	}
	var err error
	s.once.Do(func() { err = s.ch.Close() })
	return err
}

// OpenSignalingV3 opens a fabric-rendezvous-v3 signaling session with
// coordinator for any authorized application service.
func (m *Manager) OpenSignalingV3(
	ctx context.Context,
	coordinator, peer network.NodeID,
	endpoint string,
	service network.ServiceID,
	role string,
	initial []ICECandidate,
) (*SignalingV3Session, error) {
	if role != "dial" && role != "accept" {
		return nil, errSignalingV3Rejected
	}
	if !network.ValidServiceID(service) || service == RelayService || service == RendezvousService || service == SignalingV3Service {
		return nil, network.ErrService
	}
	a, err := netip.ParseAddrPort(endpoint)
	if err != nil {
		return nil, network.ErrPath
	}
	a = netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
	if a.Port() == 0 || coordinator == peer || coordinator == m.id {
		return nil, network.ErrPath
	}
	if err := ValidateRendezvousIP(a.Addr()); err != nil {
		return nil, err
	}
	validInitial, err := validateSignalingCandidates(initial, time.Now())
	if err != nil {
		return nil, err
	}
	if _, err := m.authorize(ctx, peer, service); err != nil {
		return nil, err
	}
	if _, err := m.authorize(ctx, coordinator, SignalingV3Service); err != nil {
		return nil, err
	}

	var localNonce [32]byte
	if _, err := rand.Read(localNonce[:]); err != nil {
		return nil, err
	}
	var tieBuf [8]byte
	if _, err := rand.Read(tieBuf[:]); err != nil {
		return nil, err
	}
	tieBreaker := binary.BigEndian.Uint64(tieBuf[:])

	netName := "tcp4"
	if a.Addr().Is6() {
		netName = "tcp6"
	}
	raw, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, netName, a.String())
	if err != nil {
		return nil, err
	}
	ch, err := m.Dial(ctx, raw, coordinator, SignalingV3Service)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = ch.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()

	deadline := time.Now().Add(signalingV3MatchWait + 5*time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := ch.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err := writeSignalingV3Frame(ch, signalingV3Message{
		Type:         "offer",
		Role:         role,
		Peer:         peer,
		Service:      service,
		SessionNonce: hex.EncodeToString(localNonce[:]),
		TieBreaker:   tieBreaker,
		Candidates:   validInitial,
	}); err != nil {
		return nil, err
	}
	match, err := readSignalingV3Frame(ch)
	if err != nil {
		return nil, err
	}
	if match.Type != "match" {
		return nil, errSignalingV3Rejected
	}
	combinedNonce, err := parseSessionNonceHex(match.SessionNonce)
	if err != nil {
		return nil, err
	}
	peerCands, err := validateSignalingCandidates(match.Candidates, time.Now())
	if err != nil {
		return nil, err
	}
	if _, err := m.authorize(ctx, peer, service); err != nil {
		return nil, err
	}
	if err := ch.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	keep = true
	return &SignalingV3Session{
		ch:             ch,
		sessionNonce:   combinedNonce,
		tieBreaker:     tieBreaker,
		peerTieBreaker: match.TieBreaker,
		initialPeer:    peerCands,
	}, nil
}

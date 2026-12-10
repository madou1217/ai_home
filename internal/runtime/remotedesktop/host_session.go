package remotedesktop

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// PrepareRequest is sent by a paired remote client to prepare a host-side
// QUIC Stream + Datagram bridge session.
type PrepareRequest struct {
	SessionID        string   `json:"sessionId"`
	SessionToken     string   `json:"sessionToken"`
	ClientCandidates []string `json:"clientCandidates"`
}

// PrepareResponse returns the host's reflexive/LAN UDP candidates and ephemeral
// TLS certificate SHA-256 fingerprint for pinned QUIC dialing.
type PrepareResponse struct {
	SessionID      string        `json:"sessionId"`
	HostCandidates []string      `json:"hostCandidates"`
	HostCertSHA256 string        `json:"hostCertSha256"`
	HostInfo       LocalHostInfo `json:"hostInfo"`
}

// HostSessionSummary reports one active incoming remote-desktop session on this host.
type HostSessionSummary struct {
	SessionID     string `json:"sessionId"`
	RemoteAddr    string `json:"remoteAddr,omitempty"`
	TransportPath string `json:"transportPath,omitempty"`
	Connected     bool   `json:"connected"`
	StartedAtMs   int64  `json:"startedAtMs"`
	TxBytes       int64  `json:"txBytes"`
	RxBytes       int64  `json:"rxBytes"`
	DatagramsIn   int64  `json:"datagramsIn"`
	DatagramsOut  int64  `json:"datagramsOut"`
}

// HostManager owns incoming QUIC remote-desktop sessions on a streaming host.
type HostManager struct {
	homeDir  string
	mu       sync.Mutex
	sessions map[string]*hostSession
}

// NewHostManager constructs a host session manager rooted at homeDir.
func NewHostManager(homeDir string) *HostManager {
	return &HostManager{
		homeDir:  homeDir,
		sessions: make(map[string]*hostSession),
	}
}

// Close terminates all active host sessions cleanly.
func (m *HostManager) Close() {
	m.mu.Lock()
	list := make([]*hostSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	clear(m.sessions)
	m.mu.Unlock()
	for _, s := range list {
		s.close()
	}
}

// Summaries returns live snapshots of active host sessions.
func (m *HostManager) Summaries() []HostSessionSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]HostSessionSummary, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s.summary())
	}
	return out
}

// PrepareSession opens a physical UDP socket with STUN discovery, starts an
// ephemeral TLS-pinned QUIC listener with RFC 9221 Datagrams enabled, and fires
// simultaneous NAT punch bursts toward the client's candidates.
func (m *HostManager) PrepareSession(ctx context.Context, req PrepareRequest) (PrepareResponse, error) {
	if len(req.SessionID) < 8 || len(req.SessionToken) < 16 {
		return PrepareResponse{}, errors.New("invalid_session_credentials")
	}
	ps, err := openPunchSocket(ctx)
	if err != nil {
		return PrepareResponse{}, fmt.Errorf("host_punch_socket_failed: %w", err)
	}
	cert, certFP, err := generateEphemeralCert()
	if err != nil {
		ps.close()
		return PrepareResponse{}, err
	}
	tr := &quic.Transport{Conn: ps.demux}
	listener, err := tr.Listen(serverTLSConfig(cert), bridgeQUICConfig())
	if err != nil {
		_ = tr.Close()
		ps.close()
		return PrepareResponse{}, fmt.Errorf("host_quic_listen_failed: %w", err)
	}

	lifeCtx, cancel := context.WithCancel(context.Background())
	sess := &hostSession{
		id:           req.SessionID,
		sessionToken: req.SessionToken,
		ps:           ps,
		tr:           tr,
		listener:     listener,
		ctx:          lifeCtx,
		cancel:       cancel,
		startedAtMs:  time.Now().UnixMilli(),
		udpFlows:     make(map[udpFlowKey]*hostUDPFlow),
		reassembler:  newDatagramReassembler(),
	}

	// Keep at most 2 concurrent sessions; evict oldest if needed.
	m.mu.Lock()
	if prev, ok := m.sessions[req.SessionID]; ok {
		go prev.close()
	}
	if len(m.sessions) >= 2 {
		for k, old := range m.sessions {
			if k != req.SessionID {
				delete(m.sessions, k)
				go old.close()
				break
			}
		}
	}
	m.sessions[req.SessionID] = sess
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			if cur, ok := m.sessions[req.SessionID]; ok && cur == sess {
				delete(m.sessions, req.SessionID)
			}
			m.mu.Unlock()
			sess.close()
		}()
		sess.run(req.ClientCandidates)
	}()

	return PrepareResponse{
		SessionID:      req.SessionID,
		HostCandidates: ps.candidates,
		HostCertSHA256: certFP,
		HostInfo:       InspectLocal(ctx),
	}, nil
}

type udpFlowKey struct {
	targetPort uint16
	clientPort uint16
}

type hostUDPFlow struct {
	conn     *net.UDPConn
	lastSeen atomic.Int64
}

type hostSession struct {
	id           string
	sessionToken string
	ps           *punchSocket
	tr           *quic.Transport
	listener     *quic.Listener
	ctx          context.Context
	cancel       context.CancelFunc
	startedAtMs  int64

	mu            sync.Mutex
	connected     bool
	remoteAddr    string
	transportPath string
	udpFlows      map[udpFlowKey]*hostUDPFlow
	reassembler   *datagramReassembler
	msgSeq        atomic.Uint32
	txBytes       atomic.Int64
	rxBytes       atomic.Int64
	datagramsIn   atomic.Int64
	datagramsOut  atomic.Int64
	closeOnce     sync.Once
}

func (s *hostSession) summary() HostSessionSummary {
	s.mu.Lock()
	connected := s.connected
	remote := s.remoteAddr
	pathKind := s.transportPath
	s.mu.Unlock()
	return HostSessionSummary{
		SessionID:     s.id,
		RemoteAddr:    remote,
		TransportPath: pathKind,
		Connected:     connected,
		StartedAtMs:   s.startedAtMs,
		TxBytes:       s.txBytes.Load(),
		RxBytes:       s.rxBytes.Load(),
		DatagramsIn:   s.datagramsIn.Load(),
		DatagramsOut:  s.datagramsOut.Load(),
	}
}

func (s *hostSession) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		for _, flow := range s.udpFlows {
			_ = flow.conn.Close()
		}
		clear(s.udpFlows)
		s.connected = false
		s.mu.Unlock()
		if s.listener != nil {
			_ = s.listener.Close()
		}
		if s.tr != nil {
			_ = s.tr.Close()
		}
		if s.ps != nil {
			s.ps.close()
		}
	})
}

func (s *hostSession) run(clientCandidates []string) {
	punchCtx, stopPunch := context.WithCancel(s.ctx)
	defer stopPunch()
	go firePunchBursts(punchCtx, s.ps.demux, clientCandidates, s.sessionToken, 12*time.Second)

	acceptCtx, cancelAccept := context.WithTimeout(s.ctx, 25*time.Second)
	conn, err := s.listener.Accept(acceptCtx)
	cancelAccept()
	if err != nil {
		return
	}
	defer conn.CloseWithError(0, "session_ended")
	stopPunch()

	// Authenticate Stream 0 before forwarding any loopback traffic.
	authCtx, cancelAuth := context.WithTimeout(s.ctx, 6*time.Second)
	authStream, err := conn.AcceptStream(authCtx)
	cancelAuth()
	if err != nil {
		return
	}
	if err := s.verifyAuthStream(authStream); err != nil {
		_ = authStream.Close()
		return
	}
	_ = authStream.Close()

	remoteStr := ""
	pathKind := "quic-p2p-stun"
	if conn.RemoteAddr() != nil {
		remoteStr = conn.RemoteAddr().String()
		if ap, err := netip.ParseAddrPort(remoteStr); err == nil {
			pathKind = classifyCandidatePath(ap)
		}
	}
	s.mu.Lock()
	s.connected = true
	s.remoteAddr = remoteStr
	s.transportPath = pathKind
	s.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		s.serveTCPStreams(conn)
	}()
	go func() {
		defer wg.Done()
		s.serveUDPDatagrams(conn)
	}()
	go func() {
		defer wg.Done()
		s.reapIdleUDPFlows(conn.Context())
	}()

	<-conn.Context().Done()
	s.cancel()
	wg.Wait()
}

func (s *hostSession) verifyAuthStream(stream *quic.Stream) error {
	_ = stream.SetDeadline(time.Now().Add(5 * time.Second))
	expectedLen := len(HandshakeMagic) + len(s.sessionToken)
	buf := make([]byte, expectedLen)
	if _, err := io.ReadFull(stream, buf); err != nil {
		return err
	}
	if !bytes.Equal(buf[:len(HandshakeMagic)], []byte(HandshakeMagic)) {
		return errors.New("bad_handshake_magic")
	}
	if subtle.ConstantTimeCompare(buf[len(HandshakeMagic):], []byte(s.sessionToken)) != 1 {
		return errors.New("bad_session_token")
	}
	_, err := stream.Write([]byte{0x00, 'O', 'K'})
	return err
}

func (s *hostSession) serveTCPStreams(conn *quic.Conn) {
	for {
		stream, err := conn.AcceptStream(s.ctx)
		if err != nil {
			return
		}
		go s.handleTCPStream(stream)
	}
}

func (s *hostSession) handleTCPStream(stream *quic.Stream) {
	defer stream.Close()
	var hdr [1]byte
	if _, err := io.ReadFull(stream, hdr[:]); err != nil {
		return
	}
	switch hdr[0] {
	case StreamKindPing:
		var ts [8]byte
		if _, err := io.ReadFull(stream, ts[:]); err != nil {
			return
		}
		_, _ = stream.Write(ts[:])
		return
	case StreamKindTCP:
		var portBuf [2]byte
		if _, err := io.ReadFull(stream, portBuf[:]); err != nil {
			return
		}
		port := binary.BigEndian.Uint16(portBuf[:])
		if !IsAllowedTCPPort(port) {
			return
		}
		dialer := net.Dialer{Timeout: 5 * time.Second}
		localConn, err := dialer.DialContext(s.ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return
		}
		defer localConn.Close()
		if tc, ok := localConn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		spliceBidirectional(stream, localConn, &s.txBytes, &s.rxBytes)
	}
}

func (s *hostSession) serveUDPDatagrams(conn *quic.Conn) {
	for {
		frame, err := conn.ReceiveDatagram(s.ctx)
		if err != nil {
			return
		}
		targetPort, clientPort, payload, complete := s.reassembler.push(frame)
		if !complete || !IsAllowedUDPPort(targetPort) || clientPort == 0 {
			continue
		}
		s.datagramsIn.Add(1)
		s.rxBytes.Add(int64(len(payload)))
		flow, err := s.getOrCreateUDPFlow(conn, targetPort, clientPort)
		if err != nil {
			continue
		}
		flow.lastSeen.Store(time.Now().UnixNano())
		_, _ = flow.conn.Write(payload)
	}
}

func (s *hostSession) getOrCreateUDPFlow(quicConn *quic.Conn, targetPort, clientPort uint16) (*hostUDPFlow, error) {
	key := udpFlowKey{targetPort: targetPort, clientPort: clientPort}
	s.mu.Lock()
	if existing, ok := s.udpFlows[key]; ok {
		s.mu.Unlock()
		return existing, nil
	}
	s.mu.Unlock()

	raddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(targetPort)}
	udpConn, err := net.DialUDP("udp4", nil, raddr)
	if err != nil {
		return nil, err
	}
	_ = udpConn.SetReadBuffer(4 << 20)
	_ = udpConn.SetWriteBuffer(4 << 20)

	flow := &hostUDPFlow{conn: udpConn}
	flow.lastSeen.Store(time.Now().UnixNano())

	s.mu.Lock()
	if existing, ok := s.udpFlows[key]; ok {
		s.mu.Unlock()
		_ = udpConn.Close()
		return existing, nil
	}
	s.udpFlows[key] = flow
	s.mu.Unlock()

	go s.pumpHostUDPReplies(quicConn, key, flow)
	return flow, nil
}

func (s *hostSession) pumpHostUDPReplies(quicConn *quic.Conn, key udpFlowKey, flow *hostUDPFlow) {
	defer func() {
		_ = flow.conn.Close()
		s.mu.Lock()
		if cur, ok := s.udpFlows[key]; ok && cur == flow {
			delete(s.udpFlows, key)
		}
		s.mu.Unlock()
	}()
	buf := make([]byte, 4096)
	for {
		nRead, err := flow.conn.Read(buf)
		if err != nil {
			return
		}
		if nRead <= 0 {
			continue
		}
		flow.lastSeen.Store(time.Now().UnixNano())
		msgID := uint16(s.msgSeq.Add(1))
		sent, err := sendFramedUDP(quicConn, key.targetPort, key.clientPort, msgID, buf[:nRead])
		if err != nil {
			if quicConn.Context().Err() != nil {
				return
			}
			continue
		}
		s.datagramsOut.Add(int64(sent))
		s.txBytes.Add(int64(nRead))
	}
}

func (s *hostSession) reapIdleUDPFlows(connCtx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-connCtx.Done():
			return
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			cutoff := time.Now().Add(-90 * time.Second).UnixNano()
			s.mu.Lock()
			for k, flow := range s.udpFlows {
				if flow.lastSeen.Load() < cutoff {
					_ = flow.conn.Close()
					delete(s.udpFlows, k)
				}
			}
			s.mu.Unlock()
		}
	}
}

func spliceBidirectional(a, b io.ReadWriteCloser, txCount, rxCount *atomic.Int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(b, a)
		if rxCount != nil && n > 0 {
			rxCount.Add(n)
		}
		if cw, ok := b.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = b.Close()
		}
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(a, b)
		if txCount != nil && n > 0 {
			txCount.Add(n)
		}
		if cw, ok := a.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = a.Close()
		}
	}()
	wg.Wait()
}

package remotedesktop

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/quic-go/quic-go"

	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// PrepareRequest is sent by a paired remote client to prepare a host-side
// multi-path remote-desktop bridge session (QUIC P2P x N + Direct TCP-MUX + Relay x N).
type PrepareRequest struct {
	SessionID           string          `json:"sessionId"`
	SessionToken        string          `json:"sessionToken"`
	Mode                MultipathMode   `json:"mode,omitempty"`
	ClientCandidates    []string        `json:"clientCandidates,omitempty"`
	ClientCandidateSets [][]string      `json:"clientCandidateSets,omitempty"`
	Relays              []RelayJoinSpec `json:"relays,omitempty"`
}

// PrepareResponse returns the host's per-lane reflexive/LAN UDP candidates and ephemeral
// TLS certificate SHA-256 fingerprint for pinned QUIC dialing.
type PrepareResponse struct {
	SessionID         string        `json:"sessionId"`
	HostCandidates    []string      `json:"hostCandidates"`
	HostCandidateSets [][]string    `json:"hostCandidateSets,omitempty"`
	HostCertSHA256    string        `json:"hostCertSha256"`
	HostInfo          LocalHostInfo `json:"hostInfo"`
	SupportsTCPMux    bool          `json:"supportsTcpMux"`
}

// HostSessionSummary reports one active incoming remote-desktop session on this host.
type HostSessionSummary struct {
	SessionID          string         `json:"sessionId"`
	RemoteAddr         string         `json:"remoteAddr,omitempty"`
	TransportPath      string         `json:"transportPath,omitempty"`
	MultipathMode      MultipathMode  `json:"multipathMode,omitempty"`
	ActiveLanes        int            `json:"activeLanes"`
	PhysicalInterfaces int            `json:"physicalInterfaces"`
	AggregationActive  bool           `json:"aggregationActive"`
	Lanes              []LaneSnapshot `json:"lanes,omitempty"`
	Connected          bool           `json:"connected"`
	StartedAtMs        int64          `json:"startedAtMs"`
	TxBytes            int64          `json:"txBytes"`
	RxBytes            int64          `json:"rxBytes"`
	DatagramsIn        int64          `json:"datagramsIn"`
	DatagramsOut       int64          `json:"datagramsOut"`
}

// HostManager owns incoming multi-path remote-desktop sessions on a streaming host.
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

// AddLaneRequest requests live attachment of a replacement QUIC P2P or Relay lane
// into an existing hostSession without interrupting Moonlight or Apollo.
type AddLaneRequest struct {
	SessionID        string         `json:"sessionId"`
	SessionToken     string         `json:"sessionToken"`
	LaneID           string         `json:"laneId"`
	ClientCandidates []string       `json:"clientCandidates,omitempty"`
	Relay            *RelayJoinSpec `json:"relay,omitempty"`
}

// AddLaneResponse returns host candidates + cert fingerprint when healing a QUIC P2P lane.
type AddLaneResponse struct {
	OK             bool     `json:"ok"`
	HostCandidates []string `json:"hostCandidates,omitempty"`
	HostCertSHA256 string   `json:"hostCertSha256,omitempty"`
}

// AddLane dynamically attaches a fresh QUIC P2P or BGP Relay lane onto a live hostSession.
func (m *HostManager) AddLane(ctx context.Context, req AddLaneRequest) (AddLaneResponse, error) {
	m.mu.Lock()
	sess, ok := m.sessions[req.SessionID]
	m.mu.Unlock()
	if !ok || sess == nil || sess.ctx.Err() != nil {
		return AddLaneResponse{}, errors.New("unknown_or_closed_session")
	}
	if subtle.ConstantTimeCompare([]byte(req.SessionToken), []byte(sess.sessionToken)) != 1 {
		return AddLaneResponse{}, errors.New("invalid_session_token")
	}
	if req.Relay != nil && req.Relay.WSURL != "" {
		go sess.joinRelayLane(*req.Relay)
		return AddLaneResponse{OK: true}, nil
	}
	ps, err := openPunchSocket(ctx, punchNetwork(req.ClientCandidates))
	if err != nil {
		return AddLaneResponse{}, err
	}
	cert, certFP, err := generateEphemeralCert()
	if err != nil {
		ps.close()
		return AddLaneResponse{}, err
	}
	tr := &quic.Transport{Conn: ps.demux}
	ln, err := tr.Listen(serverTLSConfig(cert), bridgeQUICConfig())
	if err != nil {
		_ = tr.Close()
		ps.close()
		return AddLaneResponse{}, err
	}
	laneID := req.LaneID
	if laneID == "" {
		laneID = "quic-p2p-heal"
	}
	go sess.acceptQUICLane(laneID, "直连 QUIC (自愈)", ps, tr, ln, req.ClientCandidates)
	return AddLaneResponse{
		OK:             true,
		HostCandidates: ps.candidates,
		HostCertSHA256: certFP,
	}, nil
}

// HandleDirectMuxWS upgrades a direct management HTTP request into a live
// direct TCP-MUX lane attached to the matching prepared hostSession.
func (m *HostManager) HandleDirectMuxWS(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("sessionId")
	token := r.URL.Query().Get("token")
	laneID := r.URL.Query().Get("lane")
	family := r.URL.Query().Get("family")
	if laneID == "" {
		laneID = "tcp-mux-direct"
	}
	if family == "" {
		family = "direct-tcp"
	}
	label := "直连 TCP-MUX"
	if family == "ssh-standby" {
		label = "管理隧道热备 (SSH)"
	} else if family == "tailscale-stream" {
		label = "Tailscale TCP-MUX"
	}

	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok || sess == nil {
		http.Error(w, "unknown_session", http.StatusNotFound)
		return
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(sess.sessionToken)) != 1 {
		http.Error(w, "invalid_token", http.StatusUnauthorized)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	lane := newWSMuxLane(
		laneID,
		"tcp-mux-direct",
		family,
		label,
		r.RemoteAddr,
		ws,
		10,
		sess.handleIncomingUDP,
		sess.handleIncomingTCP,
		sess.handleModeUpdate,
	)
	sess.attachLane(lane)
	select {
	case <-lane.Context().Done():
	case <-r.Context().Done():
		lane.Close()
	}
}

// PrepareSession opens matched QUIC candidates and standby stream transports.
// Multiple sockets on one interface share the same network capacity.
func (m *HostManager) PrepareSession(ctx context.Context, req PrepareRequest) (PrepareResponse, error) {
	if len(req.SessionID) < 8 || len(req.SessionToken) < 16 {
		return PrepareResponse{}, errors.New("invalid_session_credentials")
	}

	hostInfo := InspectLocal(ctx)
	if !hostInfo.HostInstalled || !hostInfo.HostOnline {
		return PrepareResponse{}, errors.New("remote_desktop_host_unavailable: 目标 Server 未运行 Apollo 或 Sunshine，请选择桌面宿主而非协调节点")
	}

	candidateSets := req.ClientCandidateSets
	if len(candidateSets) == 0 {
		candidateSets = [][]string{req.ClientCandidates}
	}
	if len(candidateSets) > 4 {
		candidateSets = candidateSets[:4]
	}

	cert, certFP, err := generateEphemeralCert()
	if err != nil {
		return PrepareResponse{}, err
	}

	type preparedQUIC struct {
		laneID           string
		ps               *punchSocket
		tr               *quic.Transport
		listener         *quic.Listener
		clientCandidates []string
	}

	// Match candidate families to distinct pinned interface/family sockets.
	// Repeated client ports must not manufacture extra host uplinks.
	endpoints := physicalPunchEndpoints(8)
	usedEndpoints := make(map[int]bool)
	selectedEndpoints := make([]*nf.PhysicalEndpoint, len(candidateSets))
	for idx, candidates := range candidateSets {
		wantIPv6 := punchNetwork(candidates) == "udp6"
		for epIdx, endpoint := range endpoints {
			if !usedEndpoints[epIdx] && endpoint.IP.Is6() == wantIPv6 {
				copy := endpoint
				selectedEndpoints[idx] = &copy
				usedEndpoints[epIdx] = true
				break
			}
		}
	}
	// Discover STUN mappings concurrently on the selected physical sockets.
	prepared := make([]*preparedQUIC, len(candidateSets))
	var prepWG sync.WaitGroup
	for idx, cands := range candidateSets {
		if selectedEndpoints[idx] == nil {
			continue
		}
		prepWG.Add(1)
		go func(i int, clientCands []string) {
			defer prepWG.Done()
			ps, psErr := openPunchSocketAt(ctx, *selectedEndpoints[i])
			if psErr != nil {
				return
			}
			tr := &quic.Transport{Conn: ps.demux}
			ln, lnErr := tr.Listen(serverTLSConfig(cert), bridgeQUICConfig())
			if lnErr != nil {
				_ = tr.Close()
				ps.close()
				return
			}
			prepared[i] = &preparedQUIC{
				laneID:           fmt.Sprintf("quic-p2p-%d", i+1),
				ps:               ps,
				tr:               tr,
				listener:         ln,
				clientCandidates: clientCands,
			}
		}(idx, cands)
	}
	prepWG.Wait()

	hostCandidateSets := make([][]string, len(candidateSets))
	var activePrepared []*preparedQUIC
	for idx, pq := range prepared {
		if pq != nil {
			activePrepared = append(activePrepared, pq)
			hostCandidateSets[idx] = pq.ps.candidates
		}
	}
	// TCP-MUX remains usable even when no physical UDP socket is available.

	lifeCtx, cancel := context.WithCancel(context.Background())
	sess := &hostSession{
		id:           req.SessionID,
		sessionToken: req.SessionToken,
		ctx:          lifeCtx,
		cancel:       cancel,
		startedAtMs:  time.Now().UnixMilli(),
		udpFlows:     make(map[udpFlowKey]*hostUDPFlow),
		attachedCh:   make(chan struct{}, 1),
	}
	sess.sched = newMultipathScheduler(req.Mode, func(_ transportLane) {
		sess.checkAllDown()
	})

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

	// Start QUIC acceptors for every prepared socket in parallel.
	for idx, pq := range activePrepared {
		label := fmt.Sprintf("直连 QUIC #%d", idx+1)
		go sess.acceptQUICLane(pq.laneID, label, pq.ps, pq.tr, pq.listener, pq.clientCandidates)
	}

	// Join every requested BGP cloud relay lane asynchronously in parallel.
	for _, rel := range req.Relays {
		go sess.joinRelayLane(rel)
	}

	// Session lifecycle monitor: clean up if no lane connects within 30s or all lanes close.
	go func() {
		defer func() {
			m.mu.Lock()
			if cur, ok := m.sessions[req.SessionID]; ok && cur == sess {
				delete(m.sessions, req.SessionID)
			}
			m.mu.Unlock()
			sess.close()
		}()
		go sess.reapIdleUDPFlows()

		initTimer := time.NewTimer(30 * time.Second)
		select {
		case <-sess.attachedCh:
			initTimer.Stop()
		case <-initTimer.C:
			return
		case <-sess.ctx.Done():
			initTimer.Stop()
			return
		}

		go sess.sched.RunHealthLoop(sess.ctx)
		<-sess.ctx.Done()
	}()

	var primaryCandidates []string
	if len(hostCandidateSets) > 0 {
		primaryCandidates = hostCandidateSets[0]
	}

	return PrepareResponse{
		SessionID:         req.SessionID,
		HostCandidates:    primaryCandidates,
		HostCandidateSets: hostCandidateSets,
		HostCertSHA256:    certFP,
		HostInfo:          hostInfo,
		SupportsTCPMux:    true,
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
	ctx          context.Context
	cancel       context.CancelFunc
	startedAtMs  int64

	sched *multipathScheduler

	mu         sync.Mutex
	everBound  bool
	udpFlows   map[udpFlowKey]*hostUDPFlow
	attachedCh chan struct{}
	closeOnce  sync.Once
	emptyTimer *time.Timer
}

func (s *hostSession) attachLane(lane transportLane) {
	if s.ctx.Err() != nil {
		lane.Close()
		return
	}
	s.sched.AddLane(lane)
	s.mu.Lock()
	s.everBound = true
	if s.emptyTimer != nil {
		s.emptyTimer.Stop()
		s.emptyTimer = nil
	}
	s.mu.Unlock()
	select {
	case s.attachedCh <- struct{}{}:
	default:
	}
}

func (s *hostSession) checkAllDown() {
	if s.ctx.Err() != nil {
		return
	}
	if s.sched.ActiveCount() > 0 {
		return
	}
	// Give a 30-second grace period for client auto-heal lanes to reconnect before reaping session.
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.everBound || s.emptyTimer != nil {
		return
	}
	s.emptyTimer = time.AfterFunc(30*time.Second, func() {
		if s.sched.ActiveCount() == 0 {
			s.close()
		}
	})
}

func (s *hostSession) acceptQUICLane(
	laneID, label string,
	ps *punchSocket,
	tr *quic.Transport,
	listener *quic.Listener,
	clientCandidates []string,
) {
	punchCtx, stopPunch := context.WithCancel(s.ctx)
	defer stopPunch()
	go firePunchBursts(punchCtx, ps.demux, clientCandidates, s.sessionToken, 12*time.Second)

	acceptCtx, cancelAccept := context.WithTimeout(s.ctx, 22*time.Second)
	conn, err := listener.Accept(acceptCtx)
	cancelAccept()
	if err != nil {
		_ = listener.Close()
		_ = tr.Close()
		ps.close()
		return
	}
	stopPunch()

	authCtx, cancelAuth := context.WithTimeout(s.ctx, 6*time.Second)
	authStream, err := conn.AcceptStream(authCtx)
	cancelAuth()
	if err != nil {
		_ = conn.CloseWithError(1, "auth_accept_failed")
		_ = listener.Close()
		_ = tr.Close()
		ps.close()
		return
	}
	if err := s.verifyAuthStream(authStream); err != nil {
		_ = authStream.Close()
		_ = conn.CloseWithError(1, "auth_failed")
		_ = listener.Close()
		_ = tr.Close()
		ps.close()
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
	lane := newQUICLane(
		laneID,
		pathKind,
		label,
		remoteStr,
		ps,
		tr,
		listener,
		conn,
		s.handleIncomingUDP,
		s.handleIncomingTCP,
		s.handleModeUpdate,
	)
	s.attachLane(lane)
}

func (s *hostSession) joinRelayLane(rel RelayJoinSpec) {
	if rel.WSURL == "" {
		return
	}
	label := rel.RelayName
	if label == "" {
		label = "云端中继"
	}
	lane, err := dialRelayWS(
		s.ctx,
		rel.LaneID,
		label,
		rel.RelayName,
		rel.WSURL,
		rel.FallbackWSURL,
		rel.InsecureSkipVerify,
		s.handleIncomingUDP,
		s.handleIncomingTCP,
		s.handleModeUpdate,
	)
	if err != nil {
		return
	}
	s.attachLane(lane)
}

func (s *hostSession) verifyAuthStream(stream *quic.Stream) error {
	defer stream.CancelRead(0)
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

func (s *hostSession) handleModeUpdate(mode MultipathMode) {
	s.sched.SetMode(mode)
}

func (s *hostSession) handleIncomingTCP(_ string, port uint16, stream io.ReadWriteCloser) {
	defer stream.Close()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	localConn, err := dialer.DialContext(s.ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return
	}
	defer localConn.Close()
	if tc, ok := localConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	spliceBidirectional(stream, localConn, nil, nil)
}

func (s *hostSession) handleIncomingUDP(_ string, targetPort, clientPort uint16, msgSeq uint32, payload []byte) {
	if !IsAllowedUDPPort(targetPort) || clientPort == 0 || len(payload) == 0 {
		return
	}
	if s.sched.dedup.seenBefore(targetPort, clientPort, msgSeq) {
		return
	}
	flow, err := s.getOrCreateUDPFlow(targetPort, clientPort)
	if err != nil {
		return
	}
	flow.lastSeen.Store(time.Now().UnixNano())
	_, _ = flow.conn.Write(payload)
}

func (s *hostSession) getOrCreateUDPFlow(targetPort, clientPort uint16) (*hostUDPFlow, error) {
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

	go s.pumpHostUDPReplies(key, flow)
	return flow, nil
}

func (s *hostSession) pumpHostUDPReplies(key udpFlowKey, flow *hostUDPFlow) {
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
		if _, err := s.sched.SendUDP(key.targetPort, key.clientPort, buf[:nRead]); err != nil {
			if s.ctx.Err() != nil {
				return
			}
		}
	}
}

func (s *hostSession) reapIdleUDPFlows() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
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

func (s *hostSession) summary() HostSessionSummary {
	lanes, primaryPath, primaryAddr, _, txBytes, rxBytes, dSent, dRecv, _ := s.sched.Snapshots()
	return HostSessionSummary{
		SessionID:          s.id,
		RemoteAddr:         primaryAddr,
		TransportPath:      primaryPath,
		MultipathMode:      s.sched.Mode(),
		ActiveLanes:        len(lanes),
		PhysicalInterfaces: verifiedEgressCount(lanes),
		AggregationActive:  s.sched.Mode() == MultipathModeAggregate && hasBondingLane(lanes),
		Lanes:              lanes,
		Connected:          len(lanes) > 0,
		StartedAtMs:        s.startedAtMs,
		TxBytes:            txBytes,
		RxBytes:            rxBytes,
		DatagramsIn:        dRecv,
		DatagramsOut:       dSent,
	}
}

func (s *hostSession) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		if s.emptyTimer != nil {
			s.emptyTimer.Stop()
			s.emptyTimer = nil
		}
		for _, flow := range s.udpFlows {
			_ = flow.conn.Close()
		}
		clear(s.udpFlows)
		s.mu.Unlock()
		if s.sched != nil {
			s.sched.CloseAll()
		}
	})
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

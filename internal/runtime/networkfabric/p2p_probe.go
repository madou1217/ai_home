package networkfabric

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

const P2PProbeLimit = 120 * time.Second

var (
	ErrP2PProbe            = errors.New("fabric_p2p_public_probe_failed")
	errP2PPunchReply       = errors.New("fabric_p2p_punch_reply_failed")
	errP2PPunchReplyBudget = errors.New("fabric_p2p_punch_reply_budget")
)

// P2PProbeConfig is an explicit one-shot public IPv4 probe, not route discovery
// or automatic fallback. The coordinator endpoint is control-plane loopback.
// The caller owns any SSH forward; SSH never carries this probe's data.
type P2PProbeConfig struct {
	Role, Endpoint, Interface string
	Coordinator, Peer         network.NodeID
	LocalIP                   netip.Addr
	STUNServers               []string
}

func publicProbeIPv4(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !network.IsFakeIP(ip)
}

// Validate performs no dial and must run before creating an installation.
func (c P2PProbeConfig) Validate() error {
	if (c.Role != "dial" && c.Role != "accept") || !network.ValidNodeID(c.Coordinator) || !network.ValidNodeID(c.Peer) || c.Coordinator == c.Peer {
		return ErrP2PProbe
	}
	control, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil || !control.Addr().Is4() || !control.Addr().IsLoopback() || control.Port() == 0 {
		return ErrP2PProbe
	}
	if c.Interface == "" || network.IsProxyTUNInterface(c.Interface) || !c.LocalIP.Is4() || c.LocalIP.IsLoopback() || !isUsablePhysicalIP(c.LocalIP) || len(c.STUNServers) == 0 || len(c.STUNServers) > 2 {
		return ErrP2PProbe
	}
	for _, server := range c.STUNServers {
		a, e := netip.ParseAddrPort(server)
		if e != nil || a.Port() == 0 || !publicProbeIPv4(a.Addr()) {
			return ErrP2PProbe
		}
	}
	return nil
}

func (c P2PProbeConfig) physicalEndpoint() (PhysicalEndpoint, error) {
	iface, e := net.InterfaceByName(c.Interface)
	if e != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return PhysicalEndpoint{}, ErrP2PProbe
	}
	addresses, e := iface.Addrs()
	if e != nil {
		return PhysicalEndpoint{}, e
	}
	for _, address := range addresses {
		if ip, ok := parseInterfaceAddr(address); ok && ip == c.LocalIP {
			return PhysicalEndpoint{IP: ip, Interface: iface.Name, IfIndex: iface.Index}, nil
		}
	}
	return PhysicalEndpoint{}, ErrP2PProbe
}

// P2PProbeGatherDiagnostics distinguishes the gather call from public filtering
// without exporting GatherResult.STUNErrors or any additional endpoint data.
type P2PProbeGatherDiagnostics struct {
	Code            string            `json:"code"`
	CallErrorClass  string            `json:"callErrorClass,omitempty"`
	CandidateCount  uint16            `json:"candidateCount"`
	PublicIPv4Count uint16            `json:"publicIPv4Count"`
	Stats           GatherDiagnostics `json:"stats"`
}

// Only fixed typed metadata leaves the probe; no candidate free-form strings,
// session nonce, identity key, raw datagram or payload is returned.
type P2PProbeResult struct {
	OK                      bool             `json:"ok"`
	Phase                   string           `json:"phase"`
	Step                    string           `json:"step"`
	ErrorCode               string           `json:"errorCode,omitempty"`
	FinalizeErrorCode       string           `json:"finalizeErrorCode,omitempty"`
	PostPunchRequests       int              `json:"postPunchRequests"`
	PostPunchACKs           int              `json:"postPunchAcks"`
	NodeID                  network.NodeID   `json:"nodeId"`
	PeerID                  network.NodeID   `json:"peerId"`
	CoordinatorID           network.NodeID   `json:"coordinatorId"`
	Role                    string           `json:"role"`
	Interface               string           `json:"interface"`
	LocalSocket             netip.AddrPort   `json:"localSocket"`
	LocalPublicCandidates   []netip.AddrPort `json:"localPublicCandidates"`
	SelectedPeer            netip.AddrPort   `json:"selectedPeer"`
	QUICLocal               netip.AddrPort   `json:"quicLocal"`
	QUICPeer                netip.AddrPort   `json:"quicPeer"`
	SameSocket              bool             `json:"sameSocket"`
	SentPayloadBytes        int              `json:"sentPayloadBytes"`
	ReceivedPayloadBytes    int              `json:"receivedPayloadBytes"`
	PayloadSHA256           string           `json:"payloadSha256,omitempty"`
	ConfirmationBytes       int              `json:"confirmationBytes"`
	ReceivedEOF             bool             `json:"receivedEOF"`
	PeerNormalCloseObserved bool             `json:"peerNormalCloseObserved"`
	ElapsedMS               int64            `json:"elapsedMs"`

	Gather *P2PProbeGatherDiagnostics `json:"gather,omitempty"`
}

// ProbeP2P keeps exactly one physical UDP socket from STUN through native
// punching and QUIC. It never offers private/relay candidates or retries a new
// session. Existing QUIC TLS and inner Fabric authentication remain mandatory.
func (m *Manager) ProbeP2P(ctx context.Context, cfg P2PProbeConfig) (result P2PProbeResult, err error) {
	started := time.Now()
	life, cancel := context.WithTimeout(ctx, P2PProbeLimit)
	defer cancel()
	result = P2PProbeResult{Phase: "validate", Step: "validate", NodeID: m.NodeID(), PeerID: cfg.Peer, CoordinatorID: cfg.Coordinator, Role: cfg.Role, Interface: cfg.Interface}
	// Registered first: all owned closes finish before the final success guard.
	defer func() {
		err = errors.Join(err, life.Err())
		result.OK = err == nil
		result.ErrorCode = P2PProbeErrorCode(err)
		if err != nil && result.Phase == "complete" {
			result.Phase, result.Step = "finalize", "resource_close"
		}
		result.ElapsedMS = time.Since(started).Milliseconds()
	}()
	if e := cfg.Validate(); e != nil {
		return result, e
	}
	if cfg.Peer == m.NodeID() || cfg.Coordinator == m.NodeID() {
		return result, network.ErrIdentity
	}
	if _, e := m.authorize(life, cfg.Peer, ProbeService); e != nil {
		return result, e
	}
	if _, e := m.authorize(life, cfg.Coordinator, SignalingV3Service); e != nil {
		return result, e
	}
	ep, e := cfg.physicalEndpoint()
	if e != nil {
		return result, e
	}
	udp, e := ListenPhysicalUDP(ep, 0)
	if e != nil {
		return result, e
	}
	demux := NewUDPDemuxConn(udp)
	defer func() { err = errors.Join(err, demux.Close()) }()
	result.LocalSocket = demux.LocalAddrPort()
	result.Phase, result.Step = "gather", "gather_call"
	gathered, e := GatherCandidates(life, GatherOptions{LocalV4: &ep, DemuxV4: demux, STUNServers: cfg.STUNServers, Timeout: 6 * time.Second})
	result.Gather = &P2PProbeGatherDiagnostics{
		Stats: gathered.Diagnostics, CandidateCount: uint16(len(gathered.Candidates)),
	}
	if e != nil {
		result.Gather.Code = p2pProbeGatherCode(e, 0)
		result.Gather.CallErrorClass = gatherErrorClass(e)
		return result, e
	}
	result.Step = "gather_public_filter"
	local := publicProbeCandidates(gathered.Candidates)
	result.Gather.PublicIPv4Count = uint16(len(local))
	result.Gather.Code = p2pProbeGatherCode(nil, len(local))
	if len(local) == 0 {
		return result, ErrP2PProbe
	}
	for _, c := range local {
		result.LocalPublicCandidates = append(result.LocalPublicCandidates, c.Address)
	}
	result.Phase, result.Step = "signaling", "signaling"
	session, e := m.OpenSignalingV3(life, cfg.Coordinator, cfg.Peer, cfg.Endpoint, ProbeService, cfg.Role, local)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	peer := publicProbeCandidates(session.InitialPeerCandidates())
	if len(peer) == 0 {
		return result, ErrP2PProbe
	}
	result.Phase, result.Step = "punch", "punch"
	punched, e := RunPunch(life, demux, PunchConfig{SessionNonce: session.SessionNonce(), LocalNode: m.NodeID(), PeerNode: cfg.Peer, Candidates: peer, Rounds: 3, Timeout: 4 * time.Second})
	if e != nil {
		return result, e
	}
	if !publicProbeIPv4(punched.PeerAddr.Addr()) || punched.LocalAddr != result.LocalSocket || demux.LocalAddrPort() != result.LocalSocket {
		return result, network.ErrEvidence
	}
	result.SelectedPeer = punched.PeerAddr
	result.Phase, result.Step = "quic", "quic_handshake"
	tr := &quic.Transport{Conn: demux, VerifySourceAddress: func(net.Addr) bool { return true }}
	defer func() { err = errors.Join(err, tr.Close()) }()
	conn, e := m.openP2PProbeHandoff(life, tr, demux, cfg, session.SessionNonce(), punched.PeerAddr, &result)
	if e != nil {
		return result, e
	}
	// A once-closed adapter records the actual first QUIC close error even if
	// inner Fabric closes it on a handshake error or revocation.
	result.Step = "quic_stream"
	raw, e := p2pProbeStream(life, conn, cfg.Role)
	if e != nil {
		return result, errors.Join(e, conn.CloseWithError(0, ""))
	}
	defer func() { err = errors.Join(err, raw.Close()) }()
	result.Step = "quic_endpoint"
	localAddr, lok := conn.LocalAddr().(*net.UDPAddr)
	peerAddr, pok := conn.RemoteAddr().(*net.UDPAddr)
	if !lok || !pok || localAddr.AddrPort() != result.LocalSocket || peerAddr.AddrPort() != punched.PeerAddr {
		return result, network.ErrEvidence
	}
	result.QUICLocal, result.QUICPeer = localAddr.AddrPort(), peerAddr.AddrPort()
	result.Phase, result.Step = "fabric", "fabric_handshake"
	var ch *Channel
	if cfg.Role == "dial" {
		ch, e = m.Dial(life, raw, cfg.Peer, ProbeService)
	} else {
		ch, e = m.Accept(life, raw, ProbeService)
	}
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, ch.Close()) }()
	if ch.Peer() != cfg.Peer {
		return result, network.ErrIdentity
	}
	ch.setPathMetadata("", network.QUICRendezvous, "quic", "V3 control only; same physical UDP STUN/punch/QUIC")
	result.Phase, result.Step = "exchange", "exchange"
	if e = exchangeP2PProbe(life, ch, conn, cfg.Role, &result); e != nil {
		return result, e
	}
	result.SameSocket = demux.LocalAddrPort() == result.LocalSocket
	if !result.SameSocket {
		return result, network.ErrEvidence
	}
	result.Phase, result.Step = "complete", "complete"
	return result, nil
}

func publicProbeCandidates(candidates []ICECandidate) []ICECandidate {
	out := make([]ICECandidate, 0, 2)
	for _, c := range candidates {
		if c.Type == ICECandidateSrflx && c.Protocol == "udp" && c.Family == 4 && publicProbeIPv4(c.Address.Addr()) && c.Validate(time.Now()) == nil {
			out = append(out, c)
			if len(out) == 2 {
				break
			}
		}
	}
	return out
}

// Keep the authenticated punch request lane serviced while the other peer
// finishes its bounded rounds. Receiving our ACK does not prove the peer has
// received its ACK. No new requests, candidates or handshake budget are added.
func (m *Manager) openP2PProbeHandoff(ctx context.Context, tr *quic.Transport, demux *UDPDemuxConn, cfg P2PProbeConfig, nonce [32]byte, peer netip.AddrPort, result *P2PProbeResult) (conn *quic.Conn, err error) {
	// The existing eight-second handshake also bounds any blocked ACK write.
	// Restore the shared socket's write deadline only after the responder joins.
	attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	deadline, _ := attempt.Deadline()
	if err = demux.SetWriteDeadline(deadline); err != nil {
		return nil, err
	}
	repliesCtx, stop := context.WithCancel(attempt)
	replies := p2pProbePunchReplies(repliesCtx, demux, cfg, m.NodeID(), nonce, peer)
	defer func() {
		stop()
		report := <-replies
		result.PostPunchRequests, result.PostPunchACKs = report.requests, report.acks
		err = errors.Join(err, report.err, attempt.Err(), demux.SetWriteDeadline(time.Time{}))
		if err != nil && conn != nil {
			err = errors.Join(err, conn.CloseWithError(0, ""))
			conn = nil
		}
	}()
	return m.openP2PProbeQUIC(attempt, tr, cfg, peer)
}

func (m *Manager) openP2PProbeQUIC(ctx context.Context, tr *quic.Transport, cfg P2PProbeConfig, peer netip.AddrPort) (_ *quic.Conn, err error) {
	attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if cfg.Role == "dial" {
		return tr.Dial(attempt, net.UDPAddrFromAddrPort(peer), m.quicTLSService(ctx, cfg.Peer, false, ProbeService), quicServiceConfig(ProbeService))
	}
	listener, e := tr.Listen(m.quicTLSService(ctx, cfg.Peer, true, ProbeService), quicServiceConfig(ProbeService))
	if e != nil {
		return nil, e
	}
	conn, e := listener.Accept(attempt)
	// Listener.Close does not close accepted QUIC connections.
	closeErr := listener.Close()
	if e != nil || closeErr != nil {
		if conn != nil {
			closeErr = errors.Join(closeErr, conn.CloseWithError(0, ""))
		}
		return nil, errors.Join(e, closeErr)
	}
	return conn, nil
}

package remotedesktop

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// punchPacketLen matches networkfabric's udpDemuxConn punch lane framing
// ("AIHP" magic + 1B version + 4B seq + 8B session prefix + 32B HMAC = 49B,
// plus let's keep standard 64B HMAC punch so udpDemuxConn routes it cleanly).
var numericSTUNServers = []netip.AddrPort{
	netip.MustParseAddrPort("111.206.174.3:3478"),
	netip.MustParseAddrPort("203.205.239.242:3478"),
	netip.MustParseAddrPort("74.125.250.129:19302"),
}

type punchSocket struct {
	demux          *nf.UDPDemuxConn
	localAddr      netip.AddrPort
	publicAddr     netip.AddrPort
	candidates     []string
	interfaceName  string
	interfaceIndex int
}

func openPunchSocket(ctx context.Context, preferredNetwork ...string) (*punchSocket, error) {
	out, err := nf.SelectPhysicalOutbound()
	if err != nil {
		return nil, nf.ErrNoPhysicalOutbound
	}
	ep := out.IPv4
	if len(preferredNetwork) > 0 && preferredNetwork[0] == "udp6" && out.IPv6 != nil {
		ep = out.IPv6
	}
	if ep == nil {
		ep = out.IPv6
	}
	if ep == nil {
		return nil, nf.ErrNoPhysicalOutbound
	}
	return openPunchSocketAt(ctx, *ep)
}

func openPunchSocketAt(ctx context.Context, ep nf.PhysicalEndpoint) (*punchSocket, error) {
	networkName := "udp4"
	if ep.IP.Is6() {
		networkName = "udp6"
	}
	iface, err := net.InterfaceByName(ep.Interface)
	if err != nil || iface.Index != ep.IfIndex || iface.Flags&net.FlagUp == 0 {
		return nil, nf.ErrNoPhysicalOutbound
	}
	// A local IP bind alone still follows a proxy TUN's routes on macOS and
	// Windows. Pin the actual socket to the verified physical interface.
	// Fail closed if that pin is refused; do not silently advertise direct P2P.
	lc := net.ListenConfig{Control: networktransport.BindInterfaceControl(iface)}
	pc, err := lc.ListenPacket(ctx, networkName, netip.AddrPortFrom(ep.IP, 0).String())
	if err != nil {
		return nil, err
	}
	udp, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, errors.New("physical_udp_socket_required")
	}
	// Enlarge OS UDP buffers so 4K/60-120fps video bursts never drop in kernel queues.
	_ = udp.SetReadBuffer(4 << 20)
	_ = udp.SetWriteBuffer(4 << 20)

	demux := nf.NewUDPDemuxConn(udp)
	localAP := demux.LocalAddrPort()
	ps := &punchSocket{
		demux:          demux,
		localAddr:      localAP,
		interfaceName:  ep.Interface,
		interfaceIndex: ep.IfIndex,
	}

	// Probe STUN directly on the exact same OS UDP socket so the reflexive
	// port mapping remains valid for subsequent punching and QUIC handshakes.
	if networkName == "udp4" {
		stunConn := demux.STUNConn()
		for _, srv := range numericSTUNServers {
			probeCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
			res, err := nf.STUNBindOnConn(probeCtx, stunConn, srv)
			cancel()
			if err == nil && res.MappedAddr.IsValid() && res.MappedAddr.Addr().Is4() && res.MappedAddr.Port() != 0 {
				ps.publicAddr = res.MappedAddr
				break
			}
		}
	}

	seen := make(map[string]bool, 4)
	addCandidate := func(ap netip.AddrPort) {
		if !ap.IsValid() || ap.Port() == 0 || ap.Addr().IsUnspecified() || n.IsFakeIP(ap.Addr()) {
			return
		}
		s := ap.String()
		if !seen[s] {
			seen[s] = true
			ps.candidates = append(ps.candidates, s)
		}
	}
	// Advertise only addresses on this pinned socket. Global IPv6 needs no STUN mapping.
	if localAP.IsValid() && !localAP.Addr().IsUnspecified() {
		addCandidate(localAP)
	}
	if ps.publicAddr.IsValid() {
		addCandidate(ps.publicAddr)
	}
	// The socket is pinned to exactly ep.IP / ep.Interface. Advertising other
	// interfaces at this port creates candidates on which nothing is listening.
	if len(ps.candidates) == 0 {
		_ = demux.Close()
		return nil, errors.New("no_usable_udp_candidates")
	}
	return ps, nil
}

// punchNetwork keeps each peer socket in the address family actually advertised.
func punchNetwork(candidates []string) string {
	for _, candidate := range parseCandidates(candidates) {
		if candidate.Addr().Is6() {
			return "udp6"
		}
		return "udp4"
	}
	return "udp4"
}

func (p *punchSocket) close() {
	if p != nil && p.demux != nil {
		_ = p.demux.Close()
	}
}

func buildPunchFrame(sessionToken string, seq uint32) []byte {
	// Match networkfabric's exact 80-byte "AIHP" v1 punch framing so udpDemuxConn
	// routes incoming punch datagrams to punchCh, keeping the QUIC lane spotless.
	buf := make([]byte, 80)
	copy(buf[0:4], "AIHP")
	buf[4] = 1 // punchVersion
	buf[5] = 1 // punchKindRequest
	binary.BigEndian.PutUint16(buf[6:8], uint16(seq))
	binary.BigEndian.PutUint64(buf[8:16], uint64(seq))
	mac := hmac.New(sha256.New, []byte(sessionToken))
	mac.Write(buf[0:48])
	copy(buf[48:80], mac.Sum(nil))
	return buf
}

// firePunchBursts continuously transmits short UDP NAT-pinhole packets to all
// peer candidates until ctx is canceled or duration elapses.
func firePunchBursts(ctx context.Context, demux *nf.UDPDemuxConn, candidates []string, sessionToken string, duration time.Duration) {
	targets := parseCandidates(candidates)
	if len(targets) == 0 || demux == nil {
		return
	}
	deadline := time.Now().Add(duration)
	ticker := time.NewTicker(45 * time.Millisecond)
	defer ticker.Stop()
	var seq uint32
	sendAll := func() {
		seq++
		pkt := buildPunchFrame(sessionToken, seq)
		for _, ap := range targets {
			_, _ = demux.WritePunch(pkt, ap)
		}
	}
	sendAll()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if now.After(deadline) {
				return
			}
			sendAll()
		}
	}
}

func parseCandidates(raw []string) []netip.AddrPort {
	out := make([]netip.AddrPort, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, s := range raw {
		ap, err := netip.ParseAddrPort(strings.TrimSpace(s))
		if err != nil || !ap.IsValid() || ap.Port() == 0 || n.IsFakeIP(ap.Addr()) {
			continue
		}
		k := ap.String()
		if !seen[k] {
			seen[k] = true
			out = append(out, ap)
		}
	}
	return out
}

func classifyCandidatePath(ap netip.AddrPort) string {
	addr := ap.Addr().Unmap()
	if addr.IsPrivate() {
		return "lan-direct"
	}
	// Tailscale CGNAT range 100.64.0.0/10
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return "tailscale-quic"
		}
	}
	if addr.Is6() {
		return "quic-p2p-ipv6"
	}
	return "quic-p2p-stun"
}

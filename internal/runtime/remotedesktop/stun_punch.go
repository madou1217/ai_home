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
	demux      *nf.UDPDemuxConn
	localAddr  netip.AddrPort
	publicAddr netip.AddrPort
	candidates []string
}

func openPunchSocket(ctx context.Context) (*punchSocket, error) {
	bindIP := netip.Addr{}
	if out, err := nf.SelectPhysicalOutbound(); err == nil && out.IPv4 != nil && out.IPv4.IP.IsValid() && !n.IsFakeIP(out.IPv4.IP) {
		bindIP = out.IPv4.IP
	}
	if !bindIP.IsValid() {
		bindIP = netip.MustParseAddr("0.0.0.0")
	}
	udp, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(bindIP, 0)))
	if err != nil {
		return nil, err
	}
	// Enlarge OS UDP buffers so 4K/60-120fps video bursts never drop in kernel queues.
	_ = udp.SetReadBuffer(4 << 20)
	_ = udp.SetWriteBuffer(4 << 20)

	demux := nf.NewUDPDemuxConn(udp)
	localAP := demux.LocalAddrPort()
	ps := &punchSocket{
		demux:     demux,
		localAddr: localAP,
	}

	// Probe STUN directly on the exact same OS UDP socket so the reflexive
	// port mapping remains valid for subsequent punching and QUIC handshakes.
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
	// Order candidates: local LAN first (fastest if same subnet), then STUN public IPv4.
	if localAP.IsValid() && !localAP.Addr().IsUnspecified() {
		addCandidate(localAP)
	}
	if ps.publicAddr.IsValid() {
		addCandidate(ps.publicAddr)
	}
	// Include any additional non-loopback IPv4 interfaces (e.g. Tailscale 100.64.x.x / WireGuard)
	// bound to the same local port if socket is wildcard or reachable.
	if localAP.Port() != 0 {
		for _, ip := range collectSecondaryIPv4s(localAP.Addr()) {
			addCandidate(netip.AddrPortFrom(ip, localAP.Port()))
		}
	}
	if len(ps.candidates) == 0 {
		_ = demux.Close()
		return nil, errors.New("no_usable_udp_candidates")
	}
	return ps, nil
}

func (p *punchSocket) close() {
	if p != nil && p.demux != nil {
		_ = p.demux.Close()
	}
}

func collectSecondaryIPv4s(primary netip.Addr) []netip.Addr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			ipNet, ok := raw.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipNet.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if !addr.Is4() || addr == primary || addr.IsLoopback() || addr.IsLinkLocalUnicast() || n.IsFakeIP(addr) {
				continue
			}
			out = append(out, addr)
		}
	}
	return out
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
	return "quic-p2p-stun"
}

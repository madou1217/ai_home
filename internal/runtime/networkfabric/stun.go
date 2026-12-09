package networkfabric

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const (
	stunBindingRequest         uint16 = 0x0001
	stunBindingSuccessResponse uint16 = 0x0101
	stunMagicCookie            uint32 = 0x2112A442
	stunHeaderSize                    = 20
	stunAttrMappedAddress      uint16 = 0x0001
	stunAttrXorMappedAddress   uint16 = 0x0020
	stunFamilyIPv4             byte   = 0x01
	stunFamilyIPv6             byte   = 0x02
)

var (
	// ErrSTUNInvalid indicates a malformed or mismatched STUN packet.
	ErrSTUNInvalid = errors.New("fabric_stun_invalid_response")
	// ErrSTUNTimeout indicates bounded STUN RTO retries exhausted without reply.
	ErrSTUNTimeout = errors.New("fabric_stun_timeout")
)

// DefaultSTUNServers lists public RFC 5389/8489 STUN endpoints used when the
// caller does not supply an explicit server list. DNS results are always
// filtered through network.IsFakeIP before sending any packet; when local DNS
// returns Fake-IPs, physical-interface DNS and numeric fallbacks still succeed.
var DefaultSTUNServers = []string{
	"111.206.174.3:3478",
	"stun.miwifi.com:3478",
	"stun.qq.com:3478",
	"203.205.239.242:3478",
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
	"stun1.l.google.com:19302",
	"74.125.250.129:19302",
	"[2606:4700:49::]:3478",
	"[2001:4860:4864:5:8000::1]:19302",
}

// STUNResult is one verified server-reflexive observation on a UDP socket.
type STUNResult struct {
	MappedAddr netip.AddrPort `json:"mappedAddr"`
	ServerAddr netip.AddrPort `json:"serverAddr"`
	RTT        time.Duration  `json:"rtt"`
	ObservedAt time.Time      `json:"observedAt"`
}

// IsSTUNPacket reports whether data has the RFC 5389/7983 STUN framing prefix
// (first two bits zero and the fixed 0x2112A442 magic cookie).
func IsSTUNPacket(data []byte) bool {
	return len(data) >= stunHeaderSize && data[0] < 0x02 && binary.BigEndian.Uint32(data[4:8]) == stunMagicCookie
}

// BuildSTUNBindingRequest constructs an RFC 5389/8489 STUN Binding Request
// packet (20 bytes) with a 96-bit cryptographically random transaction ID.
func BuildSTUNBindingRequest() ([]byte, [12]byte, error) {
	var txID [12]byte
	if _, err := rand.Read(txID[:]); err != nil {
		return nil, txID, err
	}
	pkt := make([]byte, stunHeaderSize)
	binary.BigEndian.PutUint16(pkt[0:2], stunBindingRequest)
	binary.BigEndian.PutUint16(pkt[2:4], 0)
	binary.BigEndian.PutUint32(pkt[4:8], stunMagicCookie)
	copy(pkt[8:20], txID[:])
	return pkt, txID, nil
}

// ParseSTUNBindingResponse validates an RFC 5389/8489 Binding Success Response
// matching expectedTxID and extracts XOR-MAPPED-ADDRESS (preferred) or
// MAPPED-ADDRESS for IPv4 or IPv6, rejecting Fake-IPs and invalid addresses.
func ParseSTUNBindingResponse(packet []byte, expectedTxID [12]byte) (netip.AddrPort, error) {
	var zero netip.AddrPort
	if len(packet) < stunHeaderSize || packet[0]&0xC0 != 0 {
		return zero, ErrSTUNInvalid
	}
	msgType := binary.BigEndian.Uint16(packet[0:2])
	msgLen := int(binary.BigEndian.Uint16(packet[2:4]))
	cookie := binary.BigEndian.Uint32(packet[4:8])
	if msgType != stunBindingSuccessResponse || cookie != stunMagicCookie {
		return zero, ErrSTUNInvalid
	}
	if !bytes.Equal(packet[8:20], expectedTxID[:]) {
		return zero, ErrSTUNInvalid
	}
	if msgLen%4 != 0 || stunHeaderSize+msgLen > len(packet) {
		return zero, ErrSTUNInvalid
	}

	var xorAddr, mappedAddr netip.AddrPort
	hasXOR, hasMapped := false, false

	body := packet[stunHeaderSize : stunHeaderSize+msgLen]
	for offset := 0; offset+4 <= len(body); {
		attrType := binary.BigEndian.Uint16(body[offset : offset+2])
		attrLen := int(binary.BigEndian.Uint16(body[offset+2 : offset+4]))
		offset += 4
		if offset+attrLen > len(body) {
			return zero, ErrSTUNInvalid
		}
		val := body[offset : offset+attrLen]
		switch attrType {
		case stunAttrXorMappedAddress:
			if ap, ok := decodeSTUNAddress(val, true, expectedTxID); ok {
				xorAddr = ap
				hasXOR = true
			}
		case stunAttrMappedAddress:
			if ap, ok := decodeSTUNAddress(val, false, expectedTxID); ok {
				mappedAddr = ap
				hasMapped = true
			}
		}
		padded := (attrLen + 3) &^ 3
		offset += padded
	}

	chosen := mappedAddr
	if hasXOR {
		chosen = xorAddr
	} else if !hasMapped {
		return zero, ErrSTUNInvalid
	}
	if !chosen.IsValid() || chosen.Port() == 0 || !isValidSTUNMappedAddr(chosen.Addr()) {
		return zero, ErrSTUNInvalid
	}
	return chosen, nil
}

func decodeSTUNAddress(val []byte, xor bool, txID [12]byte) (netip.AddrPort, bool) {
	if len(val) < 8 {
		return netip.AddrPort{}, false
	}
	family := val[1]
	port := binary.BigEndian.Uint16(val[2:4])
	if xor {
		port ^= uint16(stunMagicCookie >> 16)
	}
	if port == 0 {
		return netip.AddrPort{}, false
	}
	switch family {
	case stunFamilyIPv4:
		if len(val) != 8 {
			return netip.AddrPort{}, false
		}
		var raw [4]byte
		copy(raw[:], val[4:8])
		if xor {
			var mask [4]byte
			binary.BigEndian.PutUint32(mask[:], stunMagicCookie)
			for i := 0; i < 4; i++ {
				raw[i] ^= mask[i]
			}
		}
		return netip.AddrPortFrom(netip.AddrFrom4(raw), port), true
	case stunFamilyIPv6:
		if len(val) != 20 {
			return netip.AddrPort{}, false
		}
		var raw [16]byte
		copy(raw[:], val[4:20])
		if xor {
			var mask [16]byte
			binary.BigEndian.PutUint32(mask[0:4], stunMagicCookie)
			copy(mask[4:16], txID[:])
			for i := 0; i < 16; i++ {
				raw[i] ^= mask[i]
			}
		}
		return netip.AddrPortFrom(netip.AddrFrom16(raw).Unmap(), port), true
	default:
		return netip.AddrPort{}, false
	}
}

func isValidSTUNMappedAddr(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	if a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || network.IsFakeIP(a) {
		return false
	}
	return true
}

// STUNBindOnConn executes a bounded RFC 5389/8489 Binding Request over an
// already-bound net.PacketConn (such as udpDemuxConn.STUNConn()) so the mapped
// NAT port belongs to the exact same socket used for punching and QUIC.
func STUNBindOnConn(ctx context.Context, conn net.PacketConn, serverAddr netip.AddrPort) (STUNResult, error) {
	var zero STUNResult
	if conn == nil || !serverAddr.IsValid() || serverAddr.Port() == 0 {
		return zero, network.ErrPath
	}
	serverIP := serverAddr.Addr().Unmap().WithZone("")
	if network.IsFakeIP(serverIP) || serverIP.IsUnspecified() || serverIP.IsMulticast() || serverIP.IsLinkLocalUnicast() {
		return zero, network.ErrPath
	}
	serverAddr = netip.AddrPortFrom(serverIP, serverAddr.Port())

	req, txID, err := BuildSTUNBindingRequest()
	if err != nil {
		return zero, err
	}
	remoteUDP := net.UDPAddrFromAddrPort(serverAddr)
	rtoSchedule := []time.Duration{
		300 * time.Millisecond,
		600 * time.Millisecond,
		1200 * time.Millisecond,
	}

	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})
	defer func() {
		stop()
		_ = conn.SetReadDeadline(time.Time{})
		_ = conn.SetWriteDeadline(time.Time{})
	}()

	buf := make([]byte, 1500)
	for _, rto := range rtoSchedule {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		sentAt := time.Now()
		deadline := sentAt.Add(rto)
		if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
		_ = conn.SetWriteDeadline(deadline)
		if _, err := conn.WriteTo(req, remoteUDP); err != nil {
			if ctx.Err() != nil {
				return zero, ctx.Err()
			}
			return zero, err
		}
		for {
			if err := ctx.Err(); err != nil {
				return zero, err
			}
			now := time.Now()
			if !now.Before(deadline) {
				break
			}
			_ = conn.SetReadDeadline(deadline)
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				if ctx.Err() != nil {
					return zero, ctx.Err()
				}
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break
				}
				return zero, err
			}
			if fromUDP, ok := from.(*net.UDPAddr); ok {
				if fromUDP.AddrPort().Addr().Unmap() != serverAddr.Addr() || fromUDP.Port != int(serverAddr.Port()) {
					continue
				}
			}
			mapped, parseErr := ParseSTUNBindingResponse(buf[:n], txID)
			if parseErr != nil {
				continue
			}
			return STUNResult{
				MappedAddr: mapped,
				ServerAddr: serverAddr,
				RTT:        time.Since(sentAt),
				ObservedAt: time.Now().UTC(),
			}, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return zero, ErrSTUNTimeout
}

// STUNBind is a convenience helper that binds an ephemeral socket on local and
// queries serverAddr. Callers doing P2P punching should prefer STUNBindOnConn
// on their shared UDPDemuxConn so STUN and QUIC keep the same NAT mapping.
func STUNBind(ctx context.Context, local netip.Addr, serverAddr netip.AddrPort) (STUNResult, error) {
	if !local.IsValid() || network.IsFakeIP(local) || !serverAddr.IsValid() || network.IsFakeIP(serverAddr.Addr()) {
		return STUNResult{}, network.ErrPath
	}
	local = local.Unmap()
	serverIP := serverAddr.Addr().Unmap()
	if local.Is4() != serverIP.Is4() {
		return STUNResult{}, network.ErrPath
	}
	netName := "udp4"
	if local.Is6() {
		netName = "udp6"
	}
	conn, err := net.ListenUDP(netName, net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0)))
	if err != nil {
		return STUNResult{}, err
	}
	defer conn.Close()
	return STUNBindOnConn(ctx, conn, netip.AddrPortFrom(serverIP, serverAddr.Port()))
}

// ResolveSTUNServer resolves host:port for family (4 or 6) while fail-closed
// filtering out any synthetic Fake-IPs returned by a transparent proxy DNS.
func ResolveSTUNServer(ctx context.Context, target string, family int) ([]netip.AddrPort, error) {
	return resolveSTUNServerWithEndpoint(ctx, target, family, nil)
}

func resolveSTUNServerWithEndpoint(ctx context.Context, target string, family int, ep *PhysicalEndpoint) ([]netip.AddrPort, error) {
	target = strings.TrimSpace(target)
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, network.ErrPath
	}
	portNum, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || portNum == 0 {
		return nil, network.ErrPath
	}
	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		if ip.Is4In6() || ip.Zone() != "" {
			return nil, network.ErrPath
		}
		if network.IsFakeIP(ip) {
			return nil, network.ErrFakeIP
		}
		if !isValidSTUNMappedAddr(ip) {
			return nil, network.ErrPath
		}
		if (family == 4 && !ip.Is4()) || (family == 6 && !ip.Is6()) {
			return nil, nil
		}
		return []netip.AddrPort{netip.AddrPortFrom(ip, uint16(portNum))}, nil
	}
	lookupNet := "ip4"
	if family == 6 {
		lookupNet = "ip6"
	}
	tunPrefixes := collectProxyTUNPrefixes()
	filterIPs := func(ips []netip.Addr, rejectTUN bool) ([]netip.AddrPort, bool) {
		out := make([]netip.AddrPort, 0, len(ips))
		sawFake := false
		for _, ip := range ips {
			ip = ip.Unmap().WithZone("")
			if network.IsFakeIP(ip) || (rejectTUN && inAnyPrefix(ip, tunPrefixes)) {
				sawFake = true
				continue
			}
			if !isValidSTUNMappedAddr(ip) {
				continue
			}
			if (family == 4 && ip.Is4()) || (family == 6 && ip.Is6()) {
				out = append(out, netip.AddrPortFrom(ip, uint16(portNum)))
			}
		}
		return out, sawFake
	}

	ips, err := net.DefaultResolver.LookupNetIP(ctx, lookupNet, host)
	var sawFake bool
	if err == nil {
		var filtered []netip.AddrPort
		filtered, sawFake = filterIPs(ips, true)
		if len(filtered) > 0 {
			return filtered, nil
		}
	}
	// If local OS DNS returned synthetic Fake-IPs (transparent proxy TUN),
	// query direct public resolvers bound explicitly to the physical interface.
	if ep != nil && isUsablePhysicalIP(ep.IP) && (sawFake || err != nil) {
		dnsTargets := []string{"223.5.5.5:53", "119.29.29.29:53", "1.1.1.1:53"}
		if family == 6 {
			dnsTargets = []string{"[2400:3200::1]:53", "[2606:4700:4700::1111]:53"}
		}
		for _, dnsAddr := range dnsTargets {
			if ctx.Err() != nil {
				break
			}
			res := physicalDNSResolver(*ep, dnsAddr)
			dnsCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
			physIPs, physErr := res.LookupNetIP(dnsCtx, lookupNet, host)
			cancel()
			if physErr != nil {
				continue
			}
			filtered, physFake := filterIPs(physIPs, false)
			if len(filtered) > 0 {
				return filtered, nil
			}
			if physFake {
				sawFake = true
			}
		}
	}
	if sawFake {
		return nil, network.ErrFakeIP
	}
	if err != nil {
		return nil, err
	}
	return nil, network.ErrPath
}

func physicalDNSResolver(ep PhysicalEndpoint, dnsServer string) *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			udp, err := ListenPhysicalUDP(ep, 0)
			if err != nil {
				return nil, err
			}
			ap, err := netip.ParseAddrPort(dnsServer)
			if err != nil {
				_ = udp.Close()
				return nil, err
			}
			return &connectedUDPConn{UDPConn: udp, peer: net.UDPAddrFromAddrPort(ap)}, nil
		},
	}
}

type connectedUDPConn struct {
	*net.UDPConn
	peer *net.UDPAddr
}

func (c *connectedUDPConn) Read(b []byte) (int, error) {
	want := c.peer.AddrPort()
	want = netip.AddrPortFrom(want.Addr().Unmap(), want.Port())
	for {
		n, src, err := c.UDPConn.ReadFromUDPAddrPort(b)
		if err != nil {
			return 0, err
		}
		got := netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
		if got == want {
			return n, nil
		}
	}
}

func (c *connectedUDPConn) Write(b []byte) (int, error) {
	return c.UDPConn.WriteToUDP(b, c.peer)
}

func (c *connectedUDPConn) RemoteAddr() net.Addr { return c.peer }

func isFakeIPProxyTUNName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{"utun", "tun", "tap", "wintun", "clash", "meta", "sing-box"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// collectProxyTUNPrefixes gathers active IPv4/IPv6 prefixes bound to local
// transparent proxy TUN interfaces (such as macOS utun4 running a custom ULA
// Fake-IPv6 pool like fd12:1:1:1::/64) so system-DNS responses pointing into
// the TUN pool are detected and bypassed via physical-interface DNS.
func collectProxyTUNPrefixes() []netip.Prefix {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Prefix
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || !isFakeIPProxyTUNName(iface.Name) {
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
			addr = addr.Unmap().WithZone("")
			if addr.IsLinkLocalUnicast() || addr.IsLoopback() || addr.IsUnspecified() {
				continue
			}
			ones, bits := ipNet.Mask.Size()
			if bits == 0 || ones <= 0 {
				continue
			}
			// Only collect private/ULA or RFC 2544 ranges from TUN interfaces so a
			// VPN carrying a real public address never filters unrelated hosts.
			if !addr.IsPrivate() && !network.IsFakeIP(addr) {
				continue
			}
			if addr.Is6() && ones > 64 {
				ones = 64
			}
			if p, err := addr.Prefix(ones); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

func inAnyPrefix(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

package networkfabric

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
)

// ErrNoPhysicalOutbound indicates no verified non-TUN, non-Fake-IP physical
// network interface was available on the host.
var ErrNoPhysicalOutbound = errors.New("network_fabric_no_physical_outbound")

// PhysicalEndpoint identifies one verified physical interface and local IP.
type PhysicalEndpoint struct {
	Interface string     `json:"interface"`
	IfIndex   int        `json:"ifIndex"`
	IP        netip.Addr `json:"ip"`
}

// PhysicalOutbound captures the selected primary physical IPv4 and IPv6
// endpoints plus all verified physical candidates for ICE host gathering.
type PhysicalOutbound struct {
	IPv4  *PhysicalEndpoint  `json:"ipv4,omitempty"`
	IPv6  *PhysicalEndpoint  `json:"ipv6,omitempty"`
	AllV4 []PhysicalEndpoint `json:"allV4,omitempty"`
	AllV6 []PhysicalEndpoint `json:"allV6,omitempty"`
}

var (
	cgnatPrefix     = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleV6Pref = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// SelectPhysicalOutbound inspects host interfaces and chooses verified physical
// IPv4 and IPv6 addresses, excluding loopback, link-local, synthetic Fake-IPs,
// and proxy TUN/overlay/container interfaces.
func SelectPhysicalOutbound() (PhysicalOutbound, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return PhysicalOutbound{}, err
	}
	defaultV4 := probeOSDefaultLocal("udp4", "1.1.1.1:53")
	defaultV6 := probeOSDefaultLocal("udp6", "[2606:4700:4700::1111]:53")

	type scoredEndpoint struct {
		ep    PhysicalEndpoint
		score int
	}
	var v4List []scoredEndpoint
	var v6List []scoredEndpoint

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if network.IsProxyTUNInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		ifaceBaseScore := scorePhysicalInterface(iface)
		for _, raw := range addrs {
			ip, ok := parseInterfaceAddr(raw)
			if !ok {
				continue
			}
			if !isUsablePhysicalIP(ip) {
				continue
			}
			ep := PhysicalEndpoint{
				Interface: iface.Name,
				IfIndex:   iface.Index,
				IP:        ip,
			}
			score := ifaceBaseScore + scorePhysicalIP(ip)
			if ip.Is4() {
				if defaultV4.IsValid() && ip == defaultV4 {
					score += 500
				}
				v4List = append(v4List, scoredEndpoint{ep: ep, score: score})
			} else {
				if defaultV6.IsValid() && ip == defaultV6 {
					score += 500
				}
				v6List = append(v6List, scoredEndpoint{ep: ep, score: score})
			}
		}
	}

	sortScored := func(list []scoredEndpoint) []PhysicalEndpoint {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			if list[i].ep.IfIndex != list[j].ep.IfIndex {
				return list[i].ep.IfIndex < list[j].ep.IfIndex
			}
			return list[i].ep.IP.Compare(list[j].ep.IP) < 0
		})
		seen := make(map[netip.Addr]bool, len(list))
		out := make([]PhysicalEndpoint, 0, len(list))
		for _, item := range list {
			if seen[item.ep.IP] {
				continue
			}
			seen[item.ep.IP] = true
			out = append(out, item.ep)
		}
		return out
	}

	allV4 := sortScored(v4List)
	allV6 := sortScored(v6List)

	result := PhysicalOutbound{
		AllV4: allV4,
		AllV6: allV6,
	}
	for i := range allV4 {
		if verifyUDPBindable("udp4", allV4[i].IP) {
			ep := allV4[i]
			result.IPv4 = &ep
			break
		}
	}
	for i := range allV6 {
		if verifyUDPBindable("udp6", allV6[i].IP) {
			ep := allV6[i]
			result.IPv6 = &ep
			break
		}
	}
	if result.IPv4 == nil && result.IPv6 == nil {
		return PhysicalOutbound{}, ErrNoPhysicalOutbound
	}
	return result, nil
}

// ListenPhysicalUDP binds a UDP socket explicitly to ep.IP and pins it to
// ep.Interface using the platform's OS interface-binding option when available.
func ListenPhysicalUDP(ep PhysicalEndpoint, port uint16) (*net.UDPConn, error) {
	if !isUsablePhysicalIP(ep.IP) {
		return nil, network.ErrPath
	}
	netName := "udp4"
	if ep.IP.Is6() {
		netName = "udp6"
	}
	bindAddr := netip.AddrPortFrom(ep.IP, port).String()
	var lc net.ListenConfig
	if ep.Interface != "" && !network.IsProxyTUNInterface(ep.Interface) {
		if iface, err := net.InterfaceByName(ep.Interface); err == nil && iface.Flags&net.FlagUp != 0 {
			lc.Control = networktransport.BindInterfaceControl(iface)
		}
	}
	pc, err := lc.ListenPacket(context.Background(), netName, bindAddr)
	if err != nil && lc.Control != nil {
		// Fall back to explicit local IP bind if the OS refuses interface binding
		// (for example missing CAP_NET_RAW on Linux containers), while still
		// keeping the verified non-Fake-IP local source address.
		pc, err = (&net.ListenConfig{}).ListenPacket(context.Background(), netName, bindAddr)
	}
	if err != nil {
		return nil, err
	}
	udp, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, network.ErrPath
	}
	return udp, nil
}

func parseInterfaceAddr(raw net.Addr) (netip.Addr, bool) {
	switch v := raw.(type) {
	case *net.IPNet:
		if ip, ok := netip.AddrFromSlice(v.IP); ok {
			return ip.Unmap().WithZone(""), true
		}
	case *net.IPAddr:
		if ip, ok := netip.AddrFromSlice(v.IP); ok {
			return ip.Unmap().WithZone(""), true
		}
	default:
		if p, err := netip.ParsePrefix(raw.String()); err == nil {
			return p.Addr().Unmap().WithZone(""), true
		}
		if ip, err := netip.ParseAddr(raw.String()); err == nil {
			return ip.Unmap().WithZone(""), true
		}
	}
	return netip.Addr{}, false
}

func isUsablePhysicalIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if network.IsFakeIP(ip) {
		return false
	}
	if ip.Is4() {
		return ip != netip.MustParseAddr("255.255.255.255")
	}
	if tailscaleV6Pref.Contains(ip) {
		return false
	}
	return ip.IsGlobalUnicast()
}

func scorePhysicalInterface(iface net.Interface) int {
	score := 0
	if len(iface.HardwareAddr) > 0 {
		score += 100
	}
	if iface.Flags&net.FlagBroadcast != 0 {
		score += 50
	}
	if iface.Flags&net.FlagPointToPoint != 0 {
		score -= 80
	}
	lower := strings.ToLower(iface.Name)
	for _, pref := range []string{"en", "eth", "wlan", "wl", "ens", "enp", "eno", "ethernet", "wi-fi", "wifi"} {
		if strings.HasPrefix(lower, pref) {
			score += 80
			break
		}
	}
	return score
}

func scorePhysicalIP(ip netip.Addr) int {
	if ip.Is4() {
		if !ip.IsPrivate() && !cgnatPrefix.Contains(ip) {
			return 200
		}
		if ip.IsPrivate() {
			return 120
		}
		if cgnatPrefix.Contains(ip) {
			return 20
		}
		return 50
	}
	if !ip.IsPrivate() {
		return 200
	}
	return 60
}

// probeOSDefaultLocal queries the OS routing table without sending packets.
// Returned Fake-IPs (from a system proxy TUN) are ignored.
func probeOSDefaultLocal(networkName, target string) netip.Addr {
	conn, err := net.Dial(networkName, target)
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	udpAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}
	}
	ip := udpAddr.AddrPort().Addr().Unmap().WithZone("")
	if !isUsablePhysicalIP(ip) {
		return netip.Addr{}
	}
	return ip
}

func verifyUDPBindable(networkName string, ip netip.Addr) bool {
	c, err := net.ListenUDP(networkName, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

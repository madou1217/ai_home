package main

import (
	"net"
	"net/netip"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// networkP2PGatherLocalV4 validates only the requested interface's local
// metadata. It does not discover a route, dial a target or choose another
// interface/family if the explicit binding is unavailable.
func networkP2PGatherLocalV4(interfaceName, localIP string) (*nf.PhysicalEndpoint, error) {
	ip, err := netip.ParseAddr(localIP)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() || n.IsFakeIP(ip) || interfaceName == "" || n.IsProxyTUNInterface(interfaceName) {
		return nil, errInvalidCommand
	}
	iface, err := net.InterfaceByName(interfaceName)
	if err != nil || iface.Index <= 0 || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || n.IsProxyTUNInterface(iface.Name) {
		return nil, errInvalidCommand
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return nil, errInvalidCommand
	}
	for _, address := range addresses {
		var assigned netip.Addr
		if prefix, e := netip.ParsePrefix(address.String()); e == nil {
			assigned = prefix.Addr()
		} else if parsed, e := netip.ParseAddr(address.String()); e == nil {
			assigned = parsed
		}
		if assigned.Unmap() == ip {
			return &nf.PhysicalEndpoint{IP: ip, Interface: iface.Name, IfIndex: iface.Index}, nil
		}
	}
	return nil, errInvalidCommand
}

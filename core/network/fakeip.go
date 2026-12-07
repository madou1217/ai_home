package network

import (
	"errors"
	"net/netip"
	"strings"
)

// ErrFakeIP indicates a synthetic proxy Fake-IP or documentation range address
// was rejected by the fail-closed physical address policy.
var ErrFakeIP = errors.New("network_fake_ip_rejected")

var fakeIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"),      // RFC 2544 / Clash / Mihomo / sing-box Fake-IPv4
	netip.MustParsePrefix("fc00::/18"),          // Clash / Mihomo / sing-box Fake-IPv6
	netip.MustParsePrefix("fdfe:dcba:9876::/48"), // Synthetic proxy Fake-IPv6 ULA pool
	netip.MustParsePrefix("2001:db8::/32"),      // RFC 3849 IPv6 documentation / synthetic range
}

var proxyTUNInterfacePrefixes = []string{
	"utun",
	"tun",
	"tap",
	"wintun",
	"clash",
	"meta",
	"sing-box",
	"tailscale",
	"wg",
	"awdl",
	"llw",
	"anpi",
	"docker",
	"br-",
	"veth",
	"virbr",
	"bridge",
	"zt",
}

// IsFakeIP reports whether addr falls inside a known synthetic Fake-IPv4 or
// Fake-IPv6 range that must never be used for physical P2P/Fabric traffic.
func IsFakeIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	a := addr.Unmap().WithZone("")
	for _, prefix := range fakeIPPrefixes {
		if prefix.Contains(a) {
			return true
		}
	}
	return false
}

// IsProxyTUNInterface reports whether an OS network interface name matches a
// known proxy TUN, virtual overlay, container bridge, or Apple peer-to-peer
// interface prefix that must be excluded from automatic physical outbound selection.
func IsProxyTUNInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, prefix := range proxyTUNInterfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

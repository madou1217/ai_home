package networktransport

import (
	"context"
	"net"
	"net/netip"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type LANConfig struct {
	Interface string
	SourceIP  netip.Addr
}
type LAN struct {
	Resolve func(context.Context, network.Candidate) (LANConfig, error)
}

// LAN restricts the connection to an explicitly selected up interface and
// a destination in a prefix assigned to that interface. It does not discover
// peers or prove a physical direct route. The independent Fabric TLS pin is
// still required, even on a local network.
func (l LAN) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if c.Transport != "lan" || c.Mode != network.LANInterface {
		return nil, none, network.ErrPathMode
	}
	if l.Resolve == nil {
		return nil, none, network.ErrPath
	}
	dst, e := overlayEndpoint(c)
	if e != nil {
		return nil, none, e
	}
	cfg, e := l.Resolve(ctx, c)
	if e != nil {
		return nil, none, e
	}
	src := cfg.SourceIP
	if !src.IsValid() || src.IsUnspecified() || src.IsLoopback() || src.IsMulticast() || src.IsLinkLocalUnicast() || src.Zone() != "" || network.IsFakeIP(src) || network.IsFakeIP(dst.Addr()) || network.IsProxyTUNInterface(cfg.Interface) || dst.Addr().IsLinkLocalUnicast() || src.Is4() != dst.Addr().Is4() {
		return nil, none, network.ErrPath
	}
	iface, e := net.InterfaceByName(cfg.Interface)
	if e != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return nil, none, network.ErrEvidence
	}
	addrs, e := iface.Addrs()
	if e != nil {
		return nil, none, e
	}
	matched := false
	for _, addr := range addrs {
		p, e := netip.ParsePrefix(addr.String())
		if e == nil && p.Addr() == src && p.Bits() > 0 && p.Contains(dst.Addr()) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, none, network.ErrEvidence
	}
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IP(src.AsSlice())}, Control: bindInterface(iface)}
	raw, e := d.DialContext(ctx, "tcp", dst.String())
	if e != nil {
		return nil, none, e
	}
	local, ok := raw.LocalAddr().(*net.TCPAddr)
	if !ok || local.AddrPort().Addr().Unmap() != src.Unmap() || !remoteMatches(raw, dst) {
		raw.Close()
		return nil, none, network.ErrEvidence
	}
	return raw, overlayObservation(c, "interface-bound same-subnet TCP socket"), nil
}

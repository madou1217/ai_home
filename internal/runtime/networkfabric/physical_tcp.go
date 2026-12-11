package networkfabric

import (
	"context"
	"net"
	"net/netip"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/networktransport"
)

// Public coordinator traffic must use the selected physical interface. A TUN
// proxy can accept TCP locally while changing the public source IP and leaving
// the authenticated coordinator handshake stalled behind its ingress policy.
func dialCoordinatorTCP(ctx context.Context, endpoint netip.AddrPort) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	address := endpoint.Addr()
	network := "tcp4"
	if address.Is6() {
		network = "tcp6"
	}
	if !address.IsPrivate() && !address.IsLoopback() {
		out, err := SelectPhysicalOutbound()
		if err != nil {
			return nil, err
		}
		selected := out.IPv4
		if address.Is6() {
			selected = out.IPv6
		}
		if selected == nil {
			return nil, ErrNoPhysicalOutbound
		}
		iface, err := net.InterfaceByIndex(selected.IfIndex)
		if err != nil {
			return nil, err
		}
		dialer.LocalAddr = &net.TCPAddr{IP: net.IP(selected.IP.AsSlice())}
		dialer.Control = networktransport.BindInterfaceControl(iface)
	}
	return dialer.DialContext(ctx, network, endpoint.String())
}

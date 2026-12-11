package networkfabric

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/quic-go/quic-go"
)

func listenQUICSocket(ctx context.Context, addr netip.AddrPort) (*net.UDPConn, error) {
	networkName := "udp4"
	if addr.Addr().Is6() {
		networkName = "udp6"
	}
	lc := net.ListenConfig{}
	if out, err := SelectPhysicalOutbound(); err == nil {
		for _, ep := range append(out.AllV4, out.AllV6...) {
			if ep.IP == addr.Addr() {
				iface, err := net.InterfaceByIndex(ep.IfIndex)
				if err != nil {
					return nil, err
				}
				lc.Control = networktransport.BindInterfaceControl(iface)
				break
			}
		}
	}
	pc, err := lc.ListenPacket(ctx, networkName, addr.String())
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}

func dialQUICAddress(ctx context.Context, addr netip.AddrPort, tlsConfig *tls.Config, config *quic.Config) (*quic.Conn, error) {
	ip := addr.Addr()
	if ip.IsPrivate() || ip.IsLoopback() || !ip.Is6() {
		return quic.DialAddr(ctx, addr.String(), tlsConfig, config)
	}
	out, err := SelectPhysicalOutbound()
	if err != nil || out.IPv6 == nil {
		return nil, ErrNoPhysicalOutbound
	}
	socket, err := listenQUICSocket(ctx, netip.AddrPortFrom(out.IPv6.IP, 0))
	if err != nil {
		return nil, err
	}
	demux := NewUDPDemuxConn(socket)
	tr := &quic.Transport{Conn: demux}
	conn, err := tr.Dial(ctx, net.UDPAddrFromAddrPort(addr), tlsConfig, config)
	if err != nil {
		tr.Close()
		demux.Close()
		return nil, err
	}
	go func() { <-conn.Context().Done(); tr.Close(); demux.Close() }()
	return conn, nil
}

// dialQUICService reuses the live service listener's UDP tuple. Peer capability
// exchange opens both stateful firewalls for that tuple before the handshake.
func (m *Manager) dialQUICService(ctx context.Context, addr netip.AddrPort, service network.ServiceID, tlsConfig *tls.Config, config *quic.Config) (*quic.Conn, error) {
	if listener := m.quicServiceListener(service, addr.Addr().Is6()); listener != nil {
		return listener.transport.Dial(ctx, net.UDPAddrFromAddrPort(addr), tlsConfig, config)
	}
	return dialQUICAddress(ctx, addr, tlsConfig, config)
}

func (m *Manager) quicServiceListener(service network.ServiceID, ipv6 bool) *QUICProbeListener {
	m.mu.Lock()
	defer m.mu.Unlock()
	for listener := range m.quicListeners {
		if listener.service == service && listener.socket.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Is6() == ipv6 {
			return listener
		}
	}
	return nil
}

// PunchQUICPeer sends a bounded connectivity hint from the exact service socket.
// The caller must authenticate the peer and validate its advertised address first.
// This is routing assistance only; QUIC and Fabric still authenticate all data.
func (m *Manager) PunchQUICPeer(service network.ServiceID, endpoint string) {
	addr, err := netip.ParseAddrPort(endpoint)
	if err != nil || addr.Port() == 0 || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().IsLoopback() || addr.Addr().IsLinkLocalUnicast() || network.IsFakeIP(addr.Addr()) {
		return
	}
	if listener := m.quicServiceListener(service, addr.Addr().Is6()); listener != nil {
		_, _ = listener.socket.WriteToUDPAddrPort([]byte("AIHPUNCH"), addr)
	}
}

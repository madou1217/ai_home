// Package networktransport implements trusted in-process connection adapters.
package networktransport

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// TCP opens a literal IP TCP endpoint. It claims only tcp-endpoint, not
// LAN, NAT traversal or physical path independence. No proxy fallback.
type TCP struct{}

func (TCP) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if (c.Transport != "tcp" && !((c.Transport == "tcp-session" || c.Transport == "tcp-session-heartbeat" || c.Transport == "tcp-session-idle") && c.Service == "clipboard-bulk")) || c.Mode != network.TCP {
		return nil, none, network.ErrPathMode
	}
	host, port, err := net.SplitHostPort(c.Endpoint)
	if err != nil {
		return nil, none, network.ErrPath
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Is4In6() || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || network.IsFakeIP(ip) {
		return nil, none, network.ErrPath
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return nil, none, network.ErrPath
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.FormatUint(n, 10)))
	if err != nil {
		return nil, none, err
	}
	// Check that the returned socket has the requested actual remote IP and port.
	remote, ok := raw.RemoteAddr().(*net.TCPAddr)
	if !ok || remote.AddrPort().Addr().Unmap() != ip.Unmap() || remote.Port != int(n) {
		raw.Close()
		return nil, none, network.ErrEvidence
	}
	now := time.Now()
	return raw, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: network.TCP, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "tcp socket remote endpoint"}, nil
}

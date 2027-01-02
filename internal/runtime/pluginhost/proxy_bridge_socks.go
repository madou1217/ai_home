package pluginhost

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// This is target-aware SOCKS egress, not proxyingress's targetless HTTP stream.
// Only an original client owner calls it; its late Dial result is stored before
// cancellation checks and is closed/collected by that same original owner.
func (a *processBridgeClient) dialSOCKS(ctx context.Context, upstream processBridgeUpstream, target processBridgeTarget) error {
	if !a.allowed(target) {
		return brokerError("plugin_host_parent_expired")
	}
	var targetAddr netip.Addr
	if addr, err := netip.ParseAddr(target.host); err == nil {
		targetAddr = addr
	} else if upstream.endpoint.Scheme == "socks5" {
		// This path is available only under the explicit socks5/local-DNS
		// declaration. Managed refs are decoded as socks5h, never enter here.
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", target.host)
		if err != nil || len(addresses) == 0 || !a.allowed(target) {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
		for _, addr := range addresses {
			addr = addr.Unmap()
			if addr.IsValid() && !addr.IsUnspecified() && !addr.IsMulticast() && addr.Zone() == "" {
				targetAddr = addr
				break
			}
		}
		if !targetAddr.IsValid() {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
	}
	if !a.allowed(target) {
		return brokerError("plugin_host_parent_expired")
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(upstream.endpoint.Host, strconv.Itoa(upstream.endpoint.Port)))
	if connection != nil {
		socket := ownProcessBridgeSocket(connection)
		a.mu.Lock()
		a.output = socket
		a.mu.Unlock()
	}
	if err != nil || connection == nil || !a.allowed(target) {
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return brokerError("plugin_host_parent_expired")
	}
	if connection.SetDeadline(deadline) != nil {
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	control := a.control[:]
	method := byte(0)
	if upstream.username != "" {
		method = 2
	}
	if writeBridgeBytes(connection, []byte{5, 1, method}) != nil || readBridgeBytes(connection, control[:2]) != nil || control[0] != 5 || control[1] != method {
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	if method == 2 {
		n := 0
		control[n] = 1
		n++
		control[n] = byte(len(upstream.username))
		n++
		n += copy(control[n:], upstream.username)
		control[n] = byte(len(upstream.password))
		n++
		n += copy(control[n:], upstream.password)
		if writeBridgeBytes(connection, control[:n]) != nil || readBridgeBytes(connection, control[:2]) != nil || control[0] != 1 || control[1] != 0 {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
		clear(control) // Best-effort only, not a secret-erasure guarantee.
	}
	if !a.allowed(target) {
		return brokerError("plugin_host_parent_expired")
	}
	control[0], control[1], control[2] = 5, 1, 0
	n := 4
	switch {
	case targetAddr.Is4():
		control[3] = 1
		addr := targetAddr.As4()
		n += copy(control[n:], addr[:])
	case targetAddr.Is6():
		control[3] = 4
		addr := targetAddr.As16()
		n += copy(control[n:], addr[:])
	default:
		control[3] = 3
		control[n] = byte(len(target.host))
		n++
		n += copy(control[n:], target.host)
	}
	binary.BigEndian.PutUint16(control[n:n+2], uint16(target.port))
	n += 2
	if writeBridgeBytes(connection, control[:n]) != nil || readBridgeBytes(connection, control[:4]) != nil || control[0] != 5 || control[2] != 0 {
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	if control[1] != 0 {
		return brokerError("plugin_proxy_bridge_target_unreachable")
	}
	switch control[3] {
	case 1:
		n = 4
	case 4:
		n = 16
	case 3:
		if readBridgeBytes(connection, control[:1]) != nil || control[0] == 0 {
			return brokerError("plugin_proxy_bridge_upstream_failed")
		}
		n = int(control[0])
	default:
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	if readBridgeBytes(connection, control[:n+2]) != nil || !a.allowed(target) || connection.SetDeadline(time.Time{}) != nil {
		return brokerError("plugin_proxy_bridge_upstream_failed")
	}
	return nil
}

func readBridgeBytes(conn net.Conn, buffer []byte) error {
	_, err := io.ReadFull(conn, buffer)
	return err
}

func writeBridgeBytes(conn net.Conn, body []byte) error {
	for len(body) > 0 {
		n, err := conn.Write(body)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		body = body[n:]
	}
	return nil
}

func bridgeErrorCode(err error) string {
	if actual, ok := pluginerr.From(err); ok {
		return actual.Code
	}
	return "plugin_proxy_bridge_upstream_failed"
}

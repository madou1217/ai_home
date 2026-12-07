//go:build windows

package networktransport

import (
	"encoding/binary"
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/windows"
)

// Winsock2 IP_UNICAST_IF / IPV6_UNICAST_IF constants (ws2ipdef.h).
const (
	winIPUnicastIF   = 31
	winIPv6UnicastIF = 31
)

// BindInterfaceControl returns a net.Dialer / net.ListenConfig Control hook
// that pins TCP or UDP sockets to iface on Windows via IP_UNICAST_IF / IPV6_UNICAST_IF.
func BindInterfaceControl(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return bindInterface(iface)
}

func bindInterface(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return func(network, address string, raw syscall.RawConn) error {
		if iface == nil || iface.Index <= 0 {
			return errors.New("invalid network interface")
		}
		var inner error
		e := raw.Control(func(fd uintptr) {
			inner = func() error {
				switch network {
				case "tcp4", "udp4":
					// Per Winsock2 IP_UNICAST_IF docs, IPv4 expects the interface
					// index in network byte order (big-endian).
					var buf [4]byte
					binary.BigEndian.PutUint32(buf[:], uint32(iface.Index))
					val := int(binary.NativeEndian.Uint32(buf[:]))
					return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, winIPUnicastIF, val)
				case "tcp6", "udp6":
					// Per Winsock2 IPV6_UNICAST_IF docs, IPv6 expects host byte order.
					return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, winIPv6UnicastIF, iface.Index)
				default:
					return errors.New("unsupported socket family")
				}
			}()
		})
		if e != nil {
			return e
		}
		return inner
	}
}

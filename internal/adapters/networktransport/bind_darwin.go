package networktransport

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// BindInterfaceControl returns a net.Dialer / net.ListenConfig Control hook
// that pins TCP or UDP sockets to iface on macOS via IP_BOUND_IF / IPV6_BOUND_IF.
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
					return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, iface.Index)
				case "tcp6", "udp6":
					return unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, iface.Index)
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

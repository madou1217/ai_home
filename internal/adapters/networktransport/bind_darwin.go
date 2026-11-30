package networktransport

import (
	"errors"
	"golang.org/x/sys/unix"
	"net"
	"syscall"
)

func bindInterface(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return func(network, address string, raw syscall.RawConn) error {
		var inner error
		e := raw.Control(func(fd uintptr) {
			inner = func() error {
				if network == "tcp4" {
					return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, iface.Index)
				}
				if network == "tcp6" {
					return unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, iface.Index)
				}
				return errors.New("unsupported socket family")
			}()
		})
		if e != nil {
			return e
		}
		return inner
	}
}

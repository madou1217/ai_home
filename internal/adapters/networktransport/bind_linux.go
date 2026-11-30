package networktransport

import (
	"golang.org/x/sys/unix"
	"net"
	"syscall"
)

func bindInterface(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return func(network, address string, raw syscall.RawConn) error {
		var inner error
		e := raw.Control(func(fd uintptr) { inner = func() error { return unix.BindToDevice(int(fd), iface.Name) }() })
		if e != nil {
			return e
		}
		return inner
	}
}

package networktransport

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// BindInterfaceControl returns a net.Dialer / net.ListenConfig Control hook
// that pins TCP or UDP sockets to iface on Linux via SO_BINDTODEVICE.
func BindInterfaceControl(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return bindInterface(iface)
}

func bindInterface(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return func(network, address string, raw syscall.RawConn) error {
		if iface == nil || iface.Name == "" {
			return errors.New("invalid network interface")
		}
		var inner error
		e := raw.Control(func(fd uintptr) { inner = func() error { return unix.BindToDevice(int(fd), iface.Name) }() })
		if e != nil {
			return e
		}
		return inner
	}
}

//go:build !darwin && !linux && !windows

package networktransport

import (
	"errors"
	"net"
	"syscall"
)

// BindInterfaceControl returns a net.Dialer / net.ListenConfig Control hook
// for platforms without interface-bound socket support.
func BindInterfaceControl(iface *net.Interface) func(string, string, syscall.RawConn) error {
	return bindInterface(iface)
}

func bindInterface(*net.Interface) func(string, string, syscall.RawConn) error {
	return func(string, string, syscall.RawConn) error {
		return errors.New("interface-bound transport unsupported")
	}
}

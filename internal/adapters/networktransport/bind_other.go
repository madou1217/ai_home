//go:build !darwin && !linux

package networktransport

import (
	"errors"
	"net"
	"syscall"
)

func bindInterface(*net.Interface) func(string, string, syscall.RawConn) error {
	return func(string, string, syscall.RawConn) error {
		return errors.New("interface-bound transport unsupported")
	}
}

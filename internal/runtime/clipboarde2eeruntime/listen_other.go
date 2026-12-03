//go:build !windows

package clipboarde2eeruntime

import "syscall"

// Go's ordinary unicast TCP listener does not enable SO_REUSEPORT.
func relaySocketControl(_, _ string, _ syscall.RawConn) error { return nil }

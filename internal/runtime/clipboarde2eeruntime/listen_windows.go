package clipboarde2eeruntime

import "syscall"

// Request Winsock exclusive use of the exact local address and port.
// This is not machine-wide port ownership: Windows may allow a wildcard
// bind covering other local addresses. SO_EXCLUSIVEADDRUSE is ~SO_REUSEADDR.
func relaySocketControl(_, _ string, c syscall.RawConn) error {
	var optErr error
	if err := c.Control(func(fd uintptr) {
		optErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, ^syscall.SO_REUSEADDR, 1)
	}); err != nil {
		return err
	}
	return optErr
}

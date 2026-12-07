package networkfabric

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"syscall"

	"github.com/madou1217/ai_home/core/network"
	quic "github.com/quic-go/quic-go"
)

// wsaEACCES is WSAEACCES (10013) as observed on Windows.
const wsaEACCES syscall.Errno = 10013

// CheckInitialBulkQUICRoute is for the first unsent chunk on a fresh QUIC
// lane of an approved failover job. UDP connect asks the local kernel for a
// route without writing a datagram. Only a definite local no-route result can
// retire the lane. Let the regular transport make every other decision.
func CheckInitialBulkQUICRoute(ctx context.Context, c network.Candidate) error {
	if c.Service != ClipboardBulkService || c.Mode != network.QUICEndpoint {
		return nil
	}
	switch c.Transport {
	case "quic", "quic-mux", "quic-mux-idle":
	default:
		return nil
	}
	addr, err := netip.ParseAddrPort(c.Endpoint)
	if err != nil || addr.Port() == 0 || addr.Addr().Zone() != "" || (!addr.Addr().IsGlobalUnicast() && !addr.Addr().IsLoopback()) || network.IsFakeIP(addr.Addr()) {
		return nil
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", addr.String())
	if err == nil {
		_ = conn.Close()
		return nil
	}
	var op *net.OpError
	var call *os.SyscallError
	if ctx.Err() != nil || !errors.As(err, &op) || op.Op != "dial" || !errors.As(op.Err, &call) || call.Syscall != "connect" {
		return nil
	}
	noRoute := syscall.ENETUNREACH
	if runtime.GOOS == "windows" {
		// Winsock reports WSAENETUNREACH, distinct from Go's POSIX errno.
		noRoute = syscall.Errno(10051)
	}
	if errors.Is(call.Err, noRoute) {
		return &pathUnavailable{cause: err}
	}
	return nil
}

// transportAccessDenied reports whether err represents an operating-system
// permission denial. Detection is structural only: os.ErrPermission via
// errors.Is, plus the numeric Windows WSAEACCES errno on Windows. No error
// text is inspected.
func transportAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		if errors.As(err, &errno) && errno == wsaEACCES {
			return true
		}
	}
	return false
}

// classifyTCPDial annotates a TCP dial failure with the transport-level
// unavailability reason, leaving every other error untouched.
func classifyTCPDial(ctx context.Context, err error) error {
	if err == nil {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return err
	}
	if transportAccessDenied(err) {
		return err
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return &pathUnavailable{cause: err}
	}
	return err
}

// TransportFailureReason maps a transport error onto a fixed, sanitized
// reason enum. It never returns the raw error text.
func TransportFailureReason(err error) string {
	switch {
	case err == nil:
		return ""
	case transportAccessDenied(err):
		return "access_denied"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	}

	var handshakeTimeout *quic.HandshakeTimeoutError
	if errors.As(err, &handshakeTimeout) {
		return "quic_handshake_timeout"
	}

	var idleTimeout *quic.IdleTimeoutError
	if errors.As(err, &idleTimeout) {
		return "quic_idle_timeout"
	}

	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" && opErr.Timeout() {
		return "tcp_connect_timeout"
	}

	var unavailable *pathUnavailable
	if errors.As(err, &unavailable) {
		return "transport_unavailable"
	}

	return "rejected"
}

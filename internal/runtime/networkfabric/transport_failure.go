package networkfabric

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"syscall"

	quic "github.com/quic-go/quic-go"
)

// wsaEACCES is WSAEACCES (10013) as observed on Windows.
const wsaEACCES syscall.Errno = 10013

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

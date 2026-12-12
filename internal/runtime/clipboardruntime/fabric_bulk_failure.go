package clipboardruntime

import (
	"context"
	"errors"
	"io"
	"net"
	"os"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// bulkPhaseError preserves the cause for policy checks and adds only a
// locally selected, fixed protocol phase. Never serialize the underlying error.
var ErrNoReachableFabricPath = errors.New("no_reachable_fabric_path")

type bulkPhaseError struct {
	phase string
	cause error
}

func (e *bulkPhaseError) Error() string { return e.phase + ": " + e.cause.Error() }
func (e *bulkPhaseError) Unwrap() error { return e.cause }
func bulkPhase(phase string, e error) error {
	if e == nil {
		return nil
	}
	return &bulkPhaseError{phase: phase, cause: e}
}

// BulkFailureDetails returns safe diagnostic enums, not raw paths, addresses,
// payload bytes, or peer-supplied error strings. A failed receipt is still
// unconfirmed even if bytes may have been written.
func BulkFailureDetails(err error) (phase, reason string) {
	if err == nil {
		return "", ""
	}
	phase = "operation"
	var e *bulkPhaseError
	if errors.As(err, &e) {
		phase = e.phase
	}
	switch {
	case errors.Is(err, ErrNoReachableFabricPath):
		return phase, "no_verified_path"
	case errors.Is(err, n.ErrPath):
		return phase, "path_changed"
	case errors.Is(err, n.ErrPathMode):
		return phase, "path_mode"
	case errors.Is(err, n.ErrEpoch):
		return phase, "trust_epoch_changed"
	case errors.Is(err, nf.ErrCapacity):
		return phase, "capacity"
	case errors.Is(err, nf.ErrBulkReuseHealth):
		return phase, "quic_reuse_health"
	case errors.Is(err, context.Canceled):
		return phase, "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return phase, "deadline_exceeded"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return phase, "unexpected_eof"
	case errors.Is(err, net.ErrClosed), errors.Is(err, os.ErrClosed):
		return phase, "channel_closed"
	}
	reason = nf.TransportFailureReason(err)
	if reason == "rejected" {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			reason = "deadline_exceeded"
		}
	}
	return phase, reason
}

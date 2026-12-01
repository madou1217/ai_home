package workspaceconnector

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

func runWSLJobRunner(ctx context.Context, meta jobMeta, dir string, interrupted *atomic.Bool) error {
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		return errors.Join(errCommandTerminationUnconfirmed, err)
	}
	if spec.ProtocolVersion != 0 && spec.ProtocolVersion != wslReceiptVersionLegacy && spec.ProtocolVersion != wslReceiptVersion {
		return errCommandTerminationUnconfirmed
	}
	expected, err := wslhost.ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil || expected != spec.Fingerprint {
		return errCommandTerminationUnconfirmed
	}
	if spec.ProtocolVersion == 0 || spec.ProtocolVersion == wslReceiptVersionLegacy {
		// A queued/recovered v3 job must never be replayed by the v4 runner.
		// Route only through the legacy cancel/snapshot protocol, which keeps
		// its witness-only recovery rule and closes pre-dispatch jobs safely.
		spec.ProtocolVersion = wslReceiptVersionLegacy
		cleanupCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		snapshot, cancelErr := wslhost.Cancel(cleanupCtx, spec)
		if cancelErr != nil || !snapshot.Confirmed {
			return errors.Join(errCommandTerminationUnconfirmed, cancelErr)
		}
		return publishWSLTerminal(meta, dir, wslTerminalStatus(meta, snapshot))
	}
	// Use the guest admission lock even for cancellation before dispatch.
	// A host-only receipt would race a concurrent recovery cancellation.
	if ctx.Err() != nil {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		snapshot, err := wslhost.Cancel(cleanupCtx, spec)
		if err != nil || !snapshot.Confirmed {
			return errors.Join(errCommandTerminationUnconfirmed, err)
		}
		return publishWSLTerminal(meta, dir, wslTerminalStatus(meta, snapshot))
	}
	_, startErr := wslhost.Start(ctx, spec)
	// A failed bridge call may already have dispatched. Reconcile without
	// replaying Start; the guest admission lock fences a delayed dispatch.
	if startErr != nil {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		snapshot, err := wslhost.Cancel(cleanupCtx, spec)
		if err != nil || !snapshot.Confirmed {
			return errors.Join(errCommandTerminationUnconfirmed, startErr, err)
		}
		return publishWSLTerminal(meta, dir, wslTerminalStatus(meta, snapshot))
	}
	for {
		snapshot, snapshotErr := wslhost.Snapshot(ctx, spec, 0, 0, 1)
		if snapshotErr == nil && snapshot.Confirmed {
			return publishWSLTerminal(meta, dir, wslTerminalStatus(meta, snapshot))
		}
		if ctx.Err() != nil {
			recheckCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
			snapshot, recheckErr := wslhost.Snapshot(recheckCtx, spec, 0, 0, 1)
			if recheckErr != nil || !snapshot.Confirmed {
				snapshot, recheckErr = wslhost.Cancel(recheckCtx, spec)
			}
			stop()
			if recheckErr != nil || !snapshot.Confirmed {
				return errors.Join(errCommandTerminationUnconfirmed, recheckErr)
			}
			// Never relabel a guest receipt using the host deadline.
			return publishWSLTerminal(meta, dir, wslTerminalStatus(meta, snapshot))
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

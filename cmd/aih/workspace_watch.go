package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

var errWatchIdentityMismatch = errors.New("workspace watch authority identity mismatch")

type workspaceWatchClient interface {
	InspectAuthority(context.Context, string) (p.AuthorityView, error)
	MountRead(context.Context, string, string, any, any) error
}

type workspaceWatchLeaseRequest struct {
	p.MountLeaseRef
	p.MountWatchRequest
}

type workspaceWatchLease struct {
	client      workspaceWatchClient
	workspace   string
	ref         p.MountLeaseRef
	connectorID string
	root        string
	renewedAt   time.Time
}

func openWorkspaceWatchLease(ctx context.Context, client workspaceWatchClient, workspace string) (*workspaceWatchLease, error) {
	authority, err := client.InspectAuthority(ctx, workspace)
	if err != nil {
		return nil, err
	}
	if authority.WorkspaceID != workspace || authority.ConnectorID == "" || authority.SessionID == "" {
		return nil, errors.New("workspace watch authority identity is incomplete")
	}
	if !p.SupportsOperation(authority.Capabilities, p.OperationMountWatch) {
		return nil, p.NewProtocolError(p.CodeCapabilityNotAllowed, "workspace does not grant native mount watch")
	}
	lease := &workspaceWatchLease{client: client, workspace: workspace, connectorID: authority.ConnectorID}
	if !authority.Capabilities.MountLeaseRequired {
		return lease, nil
	}
	if !authority.Capabilities.MountLeaseProtocol ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseOpen) ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseRenew) ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseClose) {
		return nil, errors.New("workspace requires a managed mount lease but its lease-v2 grant is incomplete")
	}
	var root p.MountMetadata
	if err := client.MountRead(ctx, workspace, p.OperationMountLookup, p.MountPathRequest{Path: "."}, &root); err != nil {
		return nil, err
	}
	if root.Kind != "directory" || root.Identity == "" {
		return nil, errors.New("workspace watch authority root identity is invalid")
	}
	lease.root = root.Identity
	var opened p.MountLeaseResult
	err = client.MountRead(ctx, workspace, p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: authority.ConnectorID, RootIdentity: root.Identity,
		Writable: false,
	}, &opened)
	if err != nil {
		return nil, err
	}
	if opened.Lease == "" || opened.ConnectorID != authority.ConnectorID ||
		opened.RootIdentity != root.Identity || opened.Writable || opened.TTLMS != p.MountLeaseTTLMS {
		if opened.Lease != "" {
			lease.ref.Lease = opened.Lease
			return nil, errors.Join(errors.New("workspace watch received an invalid read-only mount lease"), lease.close())
		}
		return nil, errors.New("workspace watch received an invalid read-only mount lease")
	}
	lease.ref.Lease = opened.Lease
	lease.renewedAt = time.Now()
	return lease, nil
}

func (lease *workspaceWatchLease) request(req p.MountWatchRequest) any {
	if lease == nil || lease.ref.Lease == "" {
		return req
	}
	return workspaceWatchLeaseRequest{MountLeaseRef: lease.ref, MountWatchRequest: req}
}

func (lease *workspaceWatchLease) renewIfNeeded(ctx context.Context) error {
	if lease == nil || lease.ref.Lease == "" || time.Since(lease.renewedAt) < 10*time.Second {
		return nil
	}
	var renewed p.MountLeaseResult
	if err := lease.client.MountRead(ctx, lease.workspace, p.OperationMountLeaseRenew, lease.ref, &renewed); err != nil {
		return err
	}
	if renewed.Lease != lease.ref.Lease || renewed.ConnectorID != lease.connectorID ||
		renewed.RootIdentity != lease.root || renewed.Writable || renewed.TTLMS != p.MountLeaseTTLMS {
		return fmt.Errorf("%w: mount lease renewal identity differs", errWatchIdentityMismatch)
	}
	lease.renewedAt = time.Now()
	return nil
}

func (lease *workspaceWatchLease) close() error {
	return lease.closeWithTimeout(3 * time.Second)
}

func (lease *workspaceWatchLease) closeWithTimeout(timeout time.Duration) error {
	if lease == nil || lease.ref.Lease == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, 2*time.Second)
		var result p.MountLeaseCloseResult
		err := lease.client.MountRead(attemptCtx, lease.workspace, p.OperationMountLeaseClose, lease.ref, &result)
		cancelAttempt()
		if err != nil {
			if ctx.Err() != nil {
				return errors.Join(errors.New("workspace watch mount lease retirement unconfirmed"), err, ctx.Err())
			}
			// The previous long-poll can outlive local cancellation briefly.
			// Bound each close RPC separately, then retry the same idempotent
			// lease identity while the overall retirement budget remains.
			if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
				return err
			}
		} else if result.Closed {
			lease.ref.Lease = ""
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("workspace watch mount lease retirement unconfirmed"), ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func nextWorkspaceWatchBackoff(consecutive int) time.Duration {
	switch {
	case consecutive <= 0:
		return 0
	case consecutive == 1:
		return 250 * time.Millisecond
	case consecutive == 2:
		return time.Second
	case consecutive == 3:
		return 5 * time.Second
	default:
		return 15 * time.Second
	}
}

func waitWorkspaceWatchBackoff(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func isTerminalWatchError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errWatchIdentityMismatch) {
		return true
	}
	code := p.ErrorCode(err)
	if p.IsPermanent(code) {
		return true
	}
	switch code {
	case p.CodeStaleHandle, p.CodePermissionDenied, p.CodePathOutsideWorkspace, p.CodeInvalidPayload, p.CodeInvalidPath:
		return true
	default:
		return false
	}
}

func reopenWorkspaceWatchLease(ctx context.Context, client workspaceWatchClient, workspace, expectedConnector, expectedRoot string) (*workspaceWatchLease, error) {
	next, err := openWorkspaceWatchLease(ctx, client, workspace)
	if err != nil {
		return nil, err
	}
	if (expectedConnector != "" && next.connectorID != expectedConnector) ||
		(expectedRoot != "" && next.root != expectedRoot) {
		_ = next.close()
		return nil, fmt.Errorf("%w: connector or root changed on reconnect", errWatchIdentityMismatch)
	}
	return next, nil
}

// A cursor stream is the supported cross-OS watcher API. A reset is an
// explicit demand to rescan, not a synthesized Linux kernel inotify event.
func runWorkspaceWatch(ctx context.Context, args []string, runtime commandRuntime) (retErr error) {
	fs := flag.NewFlagSet("workspace watch", flag.ContinueOnError)
	ofFlagUsage(fs, "")
	fs.SetOutput(runtime.stderr)
	server := fs.String("server", "", "Server profile")
	workspace := fs.String("workspace-id", "", "native workspace")
	generation := fs.String("generation", "", "previous generation")
	after := fs.Uint64("after", 0, "last processed sequence")
	once := fs.Bool("once", false, "return one response")
	requireSource := fs.String("require-source", "", "fail if authority event source differs (e.g. linux-inotify-mutation-v1)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *workspace == "" || fs.NArg() != 0 || (*generation == "" && *after != 0) {
		return errors.New("workspace and valid cursor required")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, _, _, err := newWorkspaceClient(ctx, runtime, *server)
	if err != nil {
		return err
	}
	lease, err := openWorkspaceWatchLease(ctx, client, *workspace)
	if err != nil {
		return err
	}
	expectedConnectorID := lease.connectorID
	expectedRoot := lease.root
	defer func() {
		if lease != nil {
			retErr = errors.Join(retErr, lease.close())
		}
	}()
	enc := json.NewEncoder(runtime.stdout)
	req := p.MountWatchRequest{Generation: *generation, After: *after, WaitMS: 2000}
	consecutiveResets := 0
	consecutiveErrors := 0
	for {
		var result p.MountWatchResult
		err := client.MountRead(ctx, *workspace, p.OperationMountWatch, lease.request(req), &result)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if *once || isTerminalWatchError(err) {
				return err
			}
			consecutiveErrors++
			fmt.Fprintf(runtime.stderr, "workspace watch transient error (retrying in %s): %v\n", nextWorkspaceWatchBackoff(consecutiveErrors), err)
			if p.ErrorCode(err) == p.CodeMountLeaseExpired && lease != nil {
				lease.ref.Lease = ""
			}
			if !waitWorkspaceWatchBackoff(ctx, nextWorkspaceWatchBackoff(consecutiveErrors)) {
				return nil
			}
			// Re-verify authority identity and re-open lease on reconnect.
			// Never silently switch to a different connector or root identity,
			// and keep the last acknowledged cursor so the authority can replay
			// or issue an explicit reset.
			if lease != nil && lease.ref.Lease != "" {
				_ = lease.closeWithTimeout(time.Second)
				lease.ref.Lease = ""
			}
			reopened, reopenErr := reopenWorkspaceWatchLease(ctx, client, *workspace, expectedConnectorID, expectedRoot)
			if reopenErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				if isTerminalWatchError(reopenErr) {
					return reopenErr
				}
				continue
			}
			lease = reopened
			continue
		}
		consecutiveErrors = 0
		if err := p.ValidateMountWatchResult(req, result); err != nil {
			return err
		}
		if *requireSource != "" && result.Source != *requireSource {
			return errors.New("authority does not provide required watch event source")
		}
		if err := enc.Encode(result); err != nil {
			return err
		}
		if *once {
			return nil
		}
		if err := lease.renewIfNeeded(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if isTerminalWatchError(err) {
				return err
			}
			consecutiveErrors++
			if p.ErrorCode(err) == p.CodeMountLeaseExpired && lease != nil {
				lease.ref.Lease = ""
			}
			if !waitWorkspaceWatchBackoff(ctx, nextWorkspaceWatchBackoff(consecutiveErrors)) {
				return nil
			}
			if lease != nil && lease.ref.Lease != "" {
				_ = lease.closeWithTimeout(time.Second)
				lease.ref.Lease = ""
			}
			reopened, reopenErr := reopenWorkspaceWatchLease(ctx, client, *workspace, expectedConnectorID, expectedRoot)
			if reopenErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				if isTerminalWatchError(reopenErr) {
					return reopenErr
				}
				continue
			}
			lease = reopened
		}
		req.Generation, req.After = result.Generation, result.Sequence
		if result.Reset {
			consecutiveResets++
			if !waitWorkspaceWatchBackoff(ctx, nextWorkspaceWatchBackoff(consecutiveResets)) {
				return nil
			}
		} else {
			consecutiveResets = 0
		}
	}
}

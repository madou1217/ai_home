//go:build linux

package remotefsmount

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Managed native mounts require a lease-aware authority. Compatibility
// experimental entry points remain available for explicit legacy probes.
type leasedClient struct {
	client           WriteClient
	workspace, root  string
	mu               sync.Mutex
	lease, requestID string
	closed           bool
	lookupBatch      bool
	batcher          *lookupBatcher
	conditionalRead  bool
	cache            *verifiedReadCache
}

func (l *leasedClient) acquire(ctx context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return "", errors.New("mount lease client closed")
	}
	if l.lease != "" {
		return l.lease, nil
	}
	if l.requestID == "" {
		l.requestID = uuid.NewString()
	}
	var result p.MountLeaseResult
	if err := l.client.MountRead(ctx, l.workspace, p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{RequestID: l.requestID, RootIdentity: l.root, Writable: true}, &result); err != nil {
		return "", err
	}
	if result.Lease == "" || result.RootIdentity != l.root || !result.Writable || result.TTLMS != p.MountLeaseTTLMS {
		return "", errors.New("invalid mount lease response")
	}
	l.lease = result.Lease
	l.lookupBatch = result.LookupBatch
	l.conditionalRead = result.ConditionalRead
	return l.lease, nil
}
func (l *leasedClient) forget(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lease == id {
		l.lease = ""
		l.requestID = ""
		l.lookupBatch = false
		l.conditionalRead = false
		if l.cache != nil {
			l.cache.clear()
		}
	}
}
func (l *leasedClient) call(ctx context.Context, workspace, op string, in, out any, write bool) error {
	if workspace != l.workspace {
		return errors.New("mount lease workspace mismatch")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var payload map[string]json.RawMessage
	if err = json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return errors.New("mount payload must be object")
	}
	// Bound only recovery waiting. Normal calls retain their original
	// request budget; never turn a transport timeout into a replay.
	var retryDeadline time.Time
	delay := 200 * time.Millisecond
	wait := func() bool {
		if retryDeadline.IsZero() {
			retryDeadline = time.Now().Add(10 * time.Second)
		}
		remaining := time.Until(retryDeadline)
		if remaining <= 0 || ctx.Err() != nil {
			return false
		}
		timer := time.NewTimer(min(delay, remaining))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			delay = min(2*delay, time.Second)
			return time.Now().Before(retryDeadline) && ctx.Err() == nil
		}
	}
	for {
		id, e := l.acquire(ctx)
		if e != nil {
			if p.ErrorCode(e) == p.CodeMountNotDispatched && wait() {
				continue
			}
			return e
		}
		if op == p.OperationMountReadConditional && !l.conditionalSupported(id) {
			return p.NewProtocolError(p.CodeUnsupportedOperation, "conditional read not negotiated")
		}
		if op == p.OperationMountLookupBatch && !l.batchSupported(id) {
			return p.NewProtocolError(p.CodeUnsupportedOperation, "lookup batching not negotiated")
		}
		payload["mountLease"], _ = json.Marshal(id)
		if op == p.OperationMountLookup {
			var lookup p.MountPathRequest
			if json.Unmarshal(raw, &lookup) == nil && lookup.Path == "." {
				if lookup.Identity != "" && lookup.Identity != l.root {
					return p.NewProtocolError(p.CodeStaleHandle, "mount root identity differs")
				}
				payload["identity"], _ = json.Marshal(l.root)
			}
		}
		if !write && l.batcher != nil && (op == p.OperationMountLookup || op == p.OperationMountLookupBatch) {
			l.batcher.status.LookupRPCs.Add(1)
		}
		if write {
			err = l.client.MountWrite(ctx, workspace, op, payload, out)
		} else {
			err = l.client.MountRead(ctx, workspace, op, payload, out)
		}
		switch p.ErrorCode(err) {
		case p.CodeMountLeaseExpired:
			l.forget(id)
		case p.CodeMountNotDispatched:
			// A live session may reappear after Hub restart. Preserve
			// the old lease until the authority explicitly rejects it.
		default:
			return err
		}
		if !wait() {
			return err
		}
	}
}
func (l *leasedClient) MountRead(ctx context.Context, w, op string, in, out any) error {
	if w == l.workspace && l.cache != nil {
		if op == p.OperationMountRead {
			if req, ok := in.(p.MountReadRequest); ok {
				if result, ok := out.(*p.RemoteFSReadResult); ok {
					return l.readVerified(ctx, req, result)
				}
			}
		}
		if op == p.OperationMountRelease {
			if req, ok := in.(p.MountHandleRequest); ok {
				l.cache.dropHandle(req.Handle)
			}
		}
	}

	if op == p.OperationMountLookup && w == l.workspace && l.batcher != nil {
		if request, ok := in.(p.MountPathRequest); ok {
			if result, ok := out.(*p.MountMetadata); ok {
				return l.batcher.lookup(ctx, request, result)
			}
		}
	}
	return l.call(ctx, w, op, in, out, false)
}
func (l *leasedClient) batchSupported(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lease != "" && (id == "" || id == l.lease) && l.lookupBatch
}
func (l *leasedClient) disableBatch() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lookupBatch = false
}
func (l *leasedClient) MountWrite(ctx context.Context, w, op string, in, out any) error {
	return l.call(ctx, w, op, in, out, true)
}
func (l *leasedClient) renew(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			budget, cancel := context.WithTimeout(ctx, 5*time.Second)
			id, err := l.acquire(budget)
			if err == nil {
				var result p.MountLeaseResult
				err = l.client.MountRead(budget, l.workspace, p.OperationMountLeaseRenew, p.MountLeaseRef{Lease: id}, &result)
				if p.ErrorCode(err) == p.CodeMountLeaseExpired || (err == nil && (result.Lease != id || result.RootIdentity != l.root || !result.Writable || result.TTLMS != p.MountLeaseTTLMS)) {
					l.forget(id)
				}
			}
			cancel()
		}
	}
}
func (l *leasedClient) close() {
	l.mu.Lock()
	l.closed = true
	if l.cache != nil {
		l.cache.clear()
	}
	id := l.lease
	l.lease = ""
	l.mu.Unlock()
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var result p.MountLeaseCloseResult
	_ = l.client.MountRead(ctx, l.workspace, p.OperationMountLeaseClose, p.MountLeaseRef{Lease: id}, &result)
	// If transport is unavailable or active operations are draining, the
	// independent authority expiry still reaps this lease's handles.
}

// ManagedWatch exposes only a watch poll on the same root-bound lease as
// the FUSE mount. It contains no management token or general RPC method.
type ManagedWatch struct {
	RootIdentity string
	Poll         func(context.Context, p.MountWatchRequest) (p.MountWatchResult, error)
}

func MountManagedRecovering(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, error) {
	server, _, err := MountManagedWithWatch(ctx, client, workspace, mountpoint, status)
	return server, err
}
func MountManagedWithWatch(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, ManagedWatch, error) {
	if client == nil || status == nil {
		return nil, ManagedWatch{}, errors.New("managed write client and watch status required")
	}
	var root p.MountMetadata
	if err := client.MountRead(ctx, workspace, p.OperationMountLookup, p.MountPathRequest{Path: "."}, &root); err != nil {
		return nil, ManagedWatch{}, err
	}
	if root.Kind != "directory" || root.Identity == "" {
		return nil, ManagedWatch{}, errors.New("invalid authority root")
	}
	scoped := &leasedClient{client: client, workspace: workspace, root: root.Identity, cache: newVerifiedReadCache(status)}
	if _, err := scoped.acquire(ctx); err != nil {
		return nil, ManagedWatch{}, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	scoped.batcher = newLookupBatcher(lifetime, scoped, status)
	renewDone := make(chan struct{})
	go func() { defer close(renewDone); scoped.renew(lifetime) }()
	server, err := MountExperimentalRecovering(lifetime, scoped, workspace, mountpoint, status)
	if err != nil {
		cancel()
		<-renewDone
		scoped.batcher.wait()
		scoped.close()
		return nil, ManagedWatch{}, err
	}
	go func() { server.Wait(); cancel() }()
	go func() { <-lifetime.Done(); <-renewDone; scoped.batcher.wait(); scoped.close() }()
	endpoint := ManagedWatch{RootIdentity: root.Identity, Poll: func(ctx context.Context, req p.MountWatchRequest) (p.MountWatchResult, error) {
		var out p.MountWatchResult
		if err := lifetime.Err(); err != nil {
			return out, err
		}
		err := scoped.MountRead(ctx, workspace, p.OperationMountWatch, req, &out)
		if err == nil {
			err = lifetime.Err()
		}
		return out, err
	}}
	return server, endpoint, nil
}

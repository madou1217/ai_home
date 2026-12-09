//go:build linux

package remotefsmount

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Managed native mounts require a lease-aware authority. Compatibility
// experimental entry points remain available for explicit legacy probes.
type mountAuthorityInspector interface {
	InspectAuthority(context.Context, string) (p.AuthorityView, error)
}

type leasedClient struct {
	client           WriteClient
	workspace, root  string
	connectorID      string
	mu               sync.Mutex
	lease, requestID string
	revalidate       bool
	terminalErr      error
	cancel           context.CancelFunc
	lifetime         context.Context
	closed           bool
	lookupBatch      bool
	batcher          *lookupBatcher
	conditionalRead  bool
	cache            *verifiedReadCache
}

func (l *leasedClient) acquire(ctx context.Context) (string, error) {
	// Serialize lease opens for this mount. The request is idempotent, but
	// one in-flight admission avoids a late duplicate recreating a lease
	// after a concurrent close has already retired it.
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return "", errors.New("mount lease client closed")
	}
	if l.terminalErr != nil {
		err := l.terminalErr
		l.mu.Unlock()
		return "", err
	}
	if l.lease != "" && !l.revalidate {
		id := l.lease
		l.mu.Unlock()
		return id, nil
	}
	if l.requestID == "" {
		l.requestID = uuid.NewString()
	}
	requestID := l.requestID
	connectorID, root := l.connectorID, l.root

	var result p.MountLeaseResult
	err := l.client.MountRead(ctx, l.workspace, p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{
		RequestID: requestID, ConnectorID: connectorID, RootIdentity: root, Writable: true,
	}, &result)
	if err != nil {
		code := p.ErrorCode(err)
		// The authority explicitly rejected a retired admission UUID. A
		// subsequent attempt needs a new UUID, not a replay of the old one.
		// On ambiguous transport errors retain the original UUID.
		if code == p.CodeMountLeaseExpired {
			l.lease = ""
			l.requestID = ""
			l.revalidate = false
		}
		if code == p.CodeStaleHandle || p.IsPermanent(code) {
			l.terminalErr = err
			// Keep the acknowledged lease until the owning mount closes.
			// The cleanup owner must observe the retirement RPC result.
			l.requestID = ""
			l.lookupBatch = false
			l.conditionalRead = false
			if l.cache != nil {
				l.cache.clear()
			}
			cancel := l.cancel
			l.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			return "", err
		}
		l.mu.Unlock()
		return "", err
	}
	if result.Lease == "" || result.ConnectorID != connectorID || result.RootIdentity != root || !result.Writable || result.TTLMS != p.MountLeaseTTLMS {
		err = errors.New("invalid mount lease response")
		l.terminalErr = err
		l.requestID = ""
		l.lookupBatch = false
		l.conditionalRead = false
		if l.cache != nil {
			l.cache.clear()
		}
		cancel := l.cancel
		l.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		l.closeLease(result.Lease)
		return "", err
	}
	l.lease = result.Lease
	l.revalidate = false
	l.lookupBatch = result.LookupBatch
	l.conditionalRead = result.ConditionalRead
	id := l.lease
	l.mu.Unlock()
	return id, nil
}
func (l *leasedClient) forget(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lease != id {
		return
	}
	l.lease = ""
	l.requestID = ""
	l.revalidate = false
	l.lookupBatch = false
	l.conditionalRead = false
	if l.cache != nil {
		l.cache.clear()
	}
}

// revalidateLease preserves both the last acknowledged lease and the
// idempotent admission request. A transient outage may leave that lease
// alive. Re-admit before the next RPC, but retain its ID so shutdown can
// request confirmed retirement even if re-admission never succeeds.
func (l *leasedClient) revalidateLease(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.lease != id {
		return
	}
	l.revalidate = true
	l.lookupBatch = false
	l.conditionalRead = false
	if l.cache != nil {
		l.cache.clear()
	}
}

func (l *leasedClient) call(ctx context.Context, workspace, op string, in, out any, write bool) error {
	// FUSE request contexts can outlive the managed mount. Cancel outstanding
	// data RPCs before retiring the lease; control-plane close uses its own
	// bounded context and must not inherit this cancellation.
	if l.lifetime != nil {
		requestCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(l.lifetime, cancel)
		defer func() { stop(); cancel() }()
		if err := l.lifetime.Err(); err != nil {
			return err
		}
		ctx = requestCtx
	}
	if workspace != l.workspace {
		return errors.New("mount lease workspace mismatch")
	}
	var binaryWriteReq *p.MountWriteHandleRequest
	var raw []byte
	var payload map[string]json.RawMessage
	if write && op == p.OperationMountWriteHandle {
		if req, ok := in.(p.MountWriteHandleRequest); ok && len(req.Data) > 0 &&
			(req.Operation == p.MutationWrite || req.Operation == p.MutationAppend) {
			binaryWriteReq = &req
		}
	}
	if binaryWriteReq == nil {
		var err error
		raw, err = json.Marshal(in)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &payload); err != nil || payload == nil {
			return errors.New("mount payload must be object")
		}
	}
	// Bound recovery waiting. After an ambiguous transport failure, only
	// operations with an explicit read-only/idempotent contract are replayed.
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
			if retryableLeaseOpen(e) && wait() {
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
		var err error
		if binaryWriteReq != nil {
			err = l.client.MountWrite(ctx, workspace, op, p.BinaryWriteRequest{
				MountLeaseRef:           p.MountLeaseRef{Lease: id},
				MountWriteHandleRequest: *binaryWriteReq,
			}, out)
		} else {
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
		}
		retry := false
		switch p.ErrorCode(err) {
		case p.CodeMountLeaseExpired:
			l.forget(id)
			retry = true
		case p.CodeMountNotDispatched:
			// The Hub guarantees this request never reached the connector.
			// Reusing the same lease and operation is therefore safe.
			retry = true
		case p.CodeWorkspaceOffline, p.CodeConnectorDisconnected, p.CodeRequestTimeout:
			if retryableMountReadOperation(op) {
				// These errors may follow a lost response. Only replay operations
				// whose contract is read-only; mutation/open/release operations
				// retain their existing ambiguous-outcome handling.
				l.revalidateLease(id)
				retry = true
			}
		default:
			return err
		}
		if !retry || !wait() {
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
			budget, cancel := context.WithTimeout(ctx, 15*time.Second)
			id, err := l.acquireRecovering(budget)
			if err == nil {
				var result p.MountLeaseResult
				err = l.client.MountRead(budget, l.workspace, p.OperationMountLeaseRenew, p.MountLeaseRef{Lease: id}, &result)
				code := p.ErrorCode(err)
				switch {
				case code == p.CodeMountLeaseExpired:
					l.forget(id)
				case err != nil && (code == p.CodeStaleHandle || p.IsPermanent(code)):
					l.failTerminal(err)
				case err == nil && (result.Lease != id || result.ConnectorID != l.connectorID || result.RootIdentity != l.root || !result.Writable || result.TTLMS != p.MountLeaseTTLMS):
					l.failTerminal(errors.New("invalid mount lease renewal response"))
				}
			}
			cancel()
		}
	}
}
func (l *leasedClient) closeLease(id string) error {
	if id == "" {
		return nil
	}
	// Managed unmount waits up to ten seconds. Leave time to deliver the
	// retirement result, including its transport error, to that waiter.
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	for {
		var result p.MountLeaseCloseResult
		if err := l.client.MountRead(ctx, l.workspace, p.OperationMountLeaseClose, p.MountLeaseRef{Lease: id}, &result); err != nil {
			return err
		}
		if result.Closed {
			return nil
		}
		// The authority marked the lease closing but its admitted operations
		// are still draining. Close is idempotent; wait for retirement rather
		// than counting an HTTP success as a confirmed close.
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(errors.New("mount lease retirement unconfirmed"), ctx.Err())
		case <-timer.C:
		}
	}
}

func (l *leasedClient) close() error {
	l.mu.Lock()
	l.closed = true
	if l.cache != nil {
		l.cache.clear()
	}
	id := l.lease
	l.lease = ""
	l.mu.Unlock()
	// If transport is unavailable or active operations are draining, the
	// independent authority expiry still reaps this lease's handles. Return
	// the transport error rather than claiming acknowledged retirement.
	return l.closeLease(id)
}

// ManagedOperations owns a short-lived, independent writable lease for trusted
// controller operations which are not FUSE requests (for example hook
// installation or recovery). It exposes only mount RPCs, not management or
// command authority. A caller must Close it before leaving the operation.
type ManagedOperations struct {
	client   *leasedClient
	cancel   context.CancelFunc
	done     chan struct{}
	once     sync.Once
	closeErr error
}

func OpenManagedOperations(ctx context.Context, client WriteClient, workspace, expectedConnector, expectedRoot string) (*ManagedOperations, error) {
	inspector, ok := client.(mountAuthorityInspector)
	if !ok || workspace == "" {
		return nil, errors.New("managed operations require live connector identity")
	}
	authority, err := inspector.InspectAuthority(ctx, workspace)
	if err != nil {
		return nil, err
	}
	if authority.WorkspaceID != workspace || authority.ConnectorID == "" || authority.SessionID == "" ||
		(expectedConnector != "" && authority.ConnectorID != expectedConnector) {
		return nil, errors.New("managed operation connector identity differs")
	}
	if !authority.Capabilities.MountLeaseProtocol || !authority.Capabilities.MountLeaseRequired ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseOpen) ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseRenew) ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseClose) {
		return nil, errors.New("managed operations require a lease-v2 native enrollment")
	}
	var root p.MountMetadata
	if err := client.MountRead(ctx, workspace, p.OperationMountLookup, p.MountPathRequest{Path: "."}, &root); err != nil {
		return nil, err
	}
	if root.Kind != "directory" || root.Identity == "" || (expectedRoot != "" && root.Identity != expectedRoot) {
		return nil, errors.New("managed operation authority root differs")
	}
	lifetime, cancel := context.WithCancel(ctx)
	scoped := &leasedClient{client: client, workspace: workspace, root: root.Identity, connectorID: authority.ConnectorID, cancel: cancel, lifetime: lifetime}
	if _, err := scoped.acquireRecovering(lifetime); err != nil {
		cancel()
		scoped.close()
		return nil, err
	}
	m := &ManagedOperations{client: scoped, cancel: cancel, done: make(chan struct{})}
	go func() { defer close(m.done); scoped.renew(lifetime) }()
	return m, nil
}

func (m *ManagedOperations) ConnectorID() string  { return m.client.connectorID }
func (m *ManagedOperations) RootIdentity() string { return m.client.root }
func (m *ManagedOperations) MountRead(ctx context.Context, w, op string, in, out any) error {
	return m.client.MountRead(ctx, w, op, in, out)
}
func (m *ManagedOperations) MountWrite(ctx context.Context, w, op string, in, out any) error {
	return m.client.MountWrite(ctx, w, op, in, out)
}
func (m *ManagedOperations) Close() error {
	m.once.Do(func() { m.cancel(); <-m.done; m.closeErr = m.client.close() })
	return m.closeErr
}

// ManagedWatch exposes only a watch poll on the same root-bound lease as
// the FUSE mount. It contains no management token or general RPC method.
type ManagedWatch struct {
	ConnectorID  string
	RootIdentity string
	Done         <-chan struct{}
	Closed       <-chan struct{}
	closeErr     *error
	Poll         func(context.Context, p.MountWatchRequest) (p.MountWatchResult, error)
}

// WaitClosed waits for renewal, lookup workers and the bounded lease-close
// RPC to finish. A successful idempotent close response also covers an already
// retired lease. A lost response is reported, not treated as confirmed cleanup.
func (m ManagedWatch) WaitClosed(ctx context.Context) error {
	if m.Closed == nil || m.closeErr == nil {
		return errors.New("managed mount close receipt unavailable")
	}
	select {
	case <-m.Closed:
		return *m.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func MountManagedRecovering(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, error) {
	server, endpoint, err := MountManagedWithWatch(ctx, client, workspace, mountpoint, status)
	if err != nil {
		return nil, err
	}
	// This compatibility entry point has no NativeWorkspace supervisor to
	// observe endpoint.Done. Unmount directly on terminal authority loss.
	go func() {
		<-endpoint.Done
		_ = server.Unmount()
	}()
	return server, nil
}
func MountManagedWithWatch(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, ManagedWatch, error) {
	return mountManagedWithWatch(ctx, client, workspace, mountpoint, status, false)
}

// MountManagedExecutionWithWatch is reserved for the WSL sandbox bridge.
// The authority-backed FUSE view is executable only inside the mandatory
// Bubblewrap namespace; ordinary managed mounts remain noexec.
func MountManagedExecutionWithWatch(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus) (*fuse.Server, ManagedWatch, error) {
	return mountManagedWithWatch(ctx, client, workspace, mountpoint, status, true)
}

func mountManagedWithWatch(ctx context.Context, client WriteClient, workspace, mountpoint string, status *WatchStatus, allowExec bool) (*fuse.Server, ManagedWatch, error) {
	if client == nil || status == nil {
		return nil, ManagedWatch{}, errors.New("managed write client and watch status required")
	}
	inspector, ok := client.(mountAuthorityInspector)
	if !ok {
		return nil, ManagedWatch{}, errors.New("managed mount requires live connector identity inspection")
	}
	authority, err := inspector.InspectAuthority(ctx, workspace)
	if err != nil {
		return nil, ManagedWatch{}, err
	}
	if authority.WorkspaceID != workspace || authority.ConnectorID == "" || authority.SessionID == "" {
		return nil, ManagedWatch{}, errors.New("invalid live connector identity")
	}
	if !authority.Capabilities.MountLeaseProtocol || !authority.Capabilities.MountLeaseRequired ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseOpen) ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseRenew) ||
		!p.SupportsOperation(authority.Capabilities, p.OperationMountLeaseClose) {
		return nil, ManagedWatch{}, errors.New("managed mount requires a lease-v2 native enrollment with server-enforced admission, renewal and close")
	}
	var root p.MountMetadata
	if err := client.MountRead(ctx, workspace, p.OperationMountLookup, p.MountPathRequest{Path: "."}, &root); err != nil {
		return nil, ManagedWatch{}, err
	}
	if root.Kind != "directory" || root.Identity == "" {
		return nil, ManagedWatch{}, errors.New("invalid authority root")
	}
	lifetime, cancel := context.WithCancel(ctx)
	scoped := &leasedClient{
		client: client, workspace: workspace, root: root.Identity,
		connectorID: authority.ConnectorID, cancel: cancel, lifetime: lifetime,
		cache: newVerifiedReadCache(status),
	}
	if _, err := scoped.acquireRecovering(lifetime); err != nil {
		cancel()
		scoped.close()
		return nil, ManagedWatch{}, err
	}
	scoped.batcher = newLookupBatcher(lifetime, scoped, status)
	renewDone := make(chan struct{})
	go func() { defer close(renewDone); scoped.renew(lifetime) }()
	server, vol, err := mountVolume(lifetime, scoped, scoped, workspace, mountpoint, status, true, allowExec)
	if err != nil {
		cancel()
		<-renewDone
		scoped.batcher.wait()
		scoped.close()
		return nil, ManagedWatch{}, err
	}
	go func() {
		server.Wait()
		vol.drainReleases()
		cancel()
	}()
	closed := make(chan struct{})
	var closeErr error
	go func() {
		defer close(closed)
		<-lifetime.Done()
		<-renewDone
		scoped.batcher.wait()
		closeErr = scoped.close()
	}()
	endpoint := ManagedWatch{ConnectorID: authority.ConnectorID, RootIdentity: root.Identity, Done: lifetime.Done(), Closed: closed, closeErr: &closeErr, Poll: func(ctx context.Context, req p.MountWatchRequest) (p.MountWatchResult, error) {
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

func (l *leasedClient) failTerminal(err error) {
	l.mu.Lock()
	if l.terminalErr == nil {
		l.terminalErr = err
	}
	// Cancellation transfers retirement to close(), which owns the
	// final receipt. Clearing the lease here would hide close failures.
	l.requestID = ""
	l.lookupBatch = false
	l.conditionalRead = false
	if l.cache != nil {
		l.cache.clear()
	}
	cancel := l.cancel
	l.mu.Unlock()
	// A terminal authority mismatch invalidates the whole mount, not just
	// the next RPC. Propagate it to the NativeWorkspace supervisor.
	if cancel != nil {
		cancel()
	}
}

func (l *leasedClient) acquireRecovering(ctx context.Context) (string, error) {
	budget, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	delay := 200 * time.Millisecond
	var last error
	for {
		id, err := l.acquire(budget)
		if err == nil {
			return id, nil
		}
		last = err
		if !retryableLeaseOpen(err) {
			return "", err
		}
		// Lease open is idempotent by RequestID, including when the response
		// was lost after dispatch. No filesystem mutation is replayed here.
		timer := time.NewTimer(delay)
		select {
		case <-budget.Done():
			timer.Stop()
			if last != nil {
				return "", last
			}
			return "", budget.Err()
		case <-timer.C:
		}
		delay = min(2*delay, time.Second)
	}
}

func retryableMountReadOperation(op string) bool {
	switch op {
	case p.OperationMountLookup, p.OperationMountList, p.OperationMountReadlink,
		p.OperationMountRead, p.OperationMountFstat, p.OperationMountReadConditional,
		p.OperationMountLookupBatch, p.OperationMountWatch,
		p.OperationMountWriteRead, p.OperationMountWriteStat,
		p.OperationMountWriteStatus, p.OperationMountMutationOutcome:
		return true
	default:
		return false
	}
}

func retryableLeaseOpen(err error) bool {
	switch p.ErrorCode(err) {
	case p.CodeMountNotDispatched, p.CodeMountLeaseExpired,
		p.CodeWorkspaceOffline, p.CodeConnectorDisconnected, p.CodeRequestTimeout:
		return true
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

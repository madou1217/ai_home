package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const maxMountLeases = 16

// Bound the recent admission history without evicting an unexpired receipt.
const maxMountLeaseReceipts = 4096
const mountLeaseReceiptTTL = 2 * mountLeaseTTL
const maxLeaseHandles = 256
const mountLeaseTTL = time.Duration(p.MountLeaseTTLMS) * time.Millisecond

type mountLease struct {
	id, connectorID, root, requestID string
	writable                         bool
	expires                          time.Time
	active, opening                  int
	closing, retiring                bool
	retireDone                       chan struct{}
	handles                          map[string]bool // true is writable
}
type mountLeasePlane struct {
	mu              sync.Mutex
	mount           *remotefs.Authority
	writer          writePlane
	connectorID     string
	requireLease    bool
	leases          map[string]*mountLease
	owners          map[string]string
	retiredRequests map[string]time.Time
	closed          bool
}

func newMountLeasePlane(a *remotefs.Authority, w writePlane, connectorID string, requireLease bool) *mountLeasePlane {
	return &mountLeasePlane{mount: a, writer: w, connectorID: connectorID, requireLease: requireLease, leases: make(map[string]*mountLease), owners: make(map[string]string), retiredRequests: make(map[string]time.Time)}
}
func leaseExpired() error {
	return p.NewProtocolError(p.CodeMountLeaseExpired, "mount lease missing or expired before dispatch")
}
func leaseStale() error {
	return p.NewProtocolError(p.CodeStaleHandle, "descriptor does not belong to this mount lease")
}
func (l *mountLease) view() p.MountLeaseResult {
	return p.MountLeaseResult{LookupBatch: true, ConditionalRead: true, MountLeaseRef: p.MountLeaseRef{Lease: l.id}, ConnectorID: l.connectorID, RootIdentity: l.root, Writable: l.writable, TTLMS: p.MountLeaseTTLMS}
}
func (m *mountLeasePlane) releaseHandle(id string, write bool) error {
	if write {
		if m.writer == nil {
			return leaseStale()
		}
		return m.writer.ReleaseWriteHandle(p.MountHandleRequest{Handle: id})
	}
	if m.mount == nil {
		return leaseStale()
	}
	return m.mount.ReleaseOwnedHandle(id)
}

// retire removes a lease only after every descriptor has been released.
// Native closes run outside the global lease mutex, so a slow filesystem
// cannot block unrelated lease admission, renewal or dispatch. Failed
// releases remain tracked and are retried by the reaper.
func (m *mountLeasePlane) retire(id string) (bool, error) {
	m.mu.Lock()
	l := m.leases[id]
	if l == nil {
		m.mu.Unlock()
		return true, nil
	}
	l.closing = true
	if l.active != 0 || l.opening != 0 || l.retiring {
		m.mu.Unlock()
		return false, nil
	}
	l.retiring = true
	done := make(chan struct{})
	l.retireDone = done
	handles := make(map[string]bool, len(l.handles))
	for handle, write := range l.handles {
		handles[handle] = write
	}
	m.mu.Unlock()

	released := make([]string, 0, len(handles))
	var releaseErr error
	for handle, write := range handles {
		err := m.releaseHandle(handle, write)
		if err == nil || p.ErrorCode(err) == p.CodeStaleHandle {
			released = append(released, handle)
			continue
		}
		releaseErr = errors.Join(releaseErr, err)
	}

	m.mu.Lock()
	if m.leases[id] == l {
		for _, handle := range released {
			delete(l.handles, handle)
			if m.owners[handle] == id {
				delete(m.owners, handle)
			}
		}
		l.retiring = false
		l.retireDone = nil
		if l.active == 0 && l.opening == 0 && len(l.handles) == 0 {
			delete(m.leases, id)
			m.retiredRequests[l.requestID] = time.Now().Add(mountLeaseReceiptTTL)
		}
	}
	closed := m.leases[id] == nil
	close(done)
	m.mu.Unlock()
	return closed, releaseErr
}

func (m *mountLeasePlane) retireAndWait(id string) (bool, error) {
	for {
		closed, err := m.retire(id)
		if closed || err != nil {
			return closed, err
		}
		m.mu.Lock()
		l := m.leases[id]
		if l == nil {
			m.mu.Unlock()
			return true, nil
		}
		if l.active != 0 || l.opening != 0 {
			m.mu.Unlock()
			return false, nil
		}
		if !l.retiring {
			m.mu.Unlock()
			continue
		}
		done := l.retireDone
		m.mu.Unlock()
		if done == nil {
			return false, nil
		}
		<-done
	}
}

// sweepExpired only marks leases while holding the mutex. Descriptor cleanup
// is scheduled independently of unrelated admissions; explicit close and
// completion of the lease's own admitted operations may still retire it.
func (m *mountLeasePlane) sweepExpired(now time.Time) []string {
	m.mu.Lock()
	m.pruneReceiptsLocked(now)
	ids := make([]string, 0, len(m.leases))
	for id, l := range m.leases {
		if l.closing || !now.Before(l.expires) {
			l.closing = true
			if l.active == 0 && l.opening == 0 && !l.retiring {
				ids = append(ids, id)
			}
		}
	}
	m.mu.Unlock()
	return ids
}
func (m *mountLeasePlane) pruneReceiptsLocked(now time.Time) {
	for requestID, expires := range m.retiredRequests {
		if !now.Before(expires) {
			delete(m.retiredRequests, requestID)
		}
	}
}

func (m *mountLeasePlane) reapLoop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var workers sync.WaitGroup
	// The loop is the only producer. Join all scheduled retirements before
	// allowing the connector to reset its backing authority.
	defer workers.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			for _, id := range m.sweepExpired(now) {
				workers.Add(1)
				go func(leaseID string) {
					defer workers.Done()
					_, _ = m.retire(leaseID)
				}(id)
			}
		}
	}
}

// Close runs after request workers drain and before their backing planes
// are reset. A new Connector starts a new lease generation by construction.
func (m *mountLeasePlane) Close() error {
	m.mu.Lock()
	m.closed = true
	ids := make([]string, 0, len(m.leases))
	for id, l := range m.leases {
		l.closing = true
		ids = append(ids, id)
	}
	m.mu.Unlock()

	var closeErr error
	for _, id := range ids {
		closed, err := m.retireAndWait(id)
		if !closed {
			closeErr = errors.Join(closeErr, err, errors.New("mount lease still has active or unreleased descriptors"))
		}
	}
	return closeErr
}
func (m *mountLeasePlane) open(ctx context.Context, r p.MountLeaseOpenRequest) (any, error) {
	requestID, parseErr := uuid.Parse(r.RequestID)
	if parseErr != nil || requestID == uuid.Nil || requestID.String() != r.RequestID {
		return nil, p.NewProtocolError(p.CodeInvalidPayload, "canonical mount lease request UUID required")
	}
	if m.mount == nil || m.connectorID == "" || r.ConnectorID == "" || len(r.ConnectorID) > 256 || r.RootIdentity == "" || len(r.RootIdentity) > 256 {
		return nil, p.NewProtocolError(p.CodeInvalidPayload, "connector and mount root identities required")
	}
	if r.ConnectorID != m.connectorID {
		return nil, leaseStale()
	}
	if r.Writable && m.writer == nil {
		return nil, p.NewProtocolError(p.CodeCapabilityNotAllowed, "writable authority required")
	}
	raw, _ := json.Marshal(p.MountPathRequest{Path: ".", Identity: r.RootIdentity})
	v, err := m.mount.Execute(ctx, p.OperationMountLookup, raw)
	if err != nil {
		return nil, remoteFSError(err)
	}
	md, ok := v.(p.MountMetadata)
	if !ok || md.Identity != r.RootIdentity || md.Kind != "directory" {
		return nil, leaseStale()
	}
	if r.Writable {
		if err = m.writer.ValidateAuthority(r.RootIdentity); err != nil {
			return nil, remoteFSError(err)
		}
	}
	// Reclamation belongs to the reaper, never to an unrelated admission.
	m.sweepExpired(time.Now())
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, leaseExpired()
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if _, retired := m.retiredRequests[r.RequestID]; retired {
		return nil, leaseExpired()
	}
	for _, existing := range m.leases {
		if existing.requestID != r.RequestID {
			continue
		}
		if existing.closing || !time.Now().Before(existing.expires) {
			existing.closing = true
			return nil, leaseExpired()
		}
		if existing.connectorID != r.ConnectorID || existing.root != r.RootIdentity || existing.writable != r.Writable {
			return nil, p.NewProtocolError(p.CodeVersionConflict, "mount lease request scope differs")
		}
		existing.expires = time.Now().Add(mountLeaseTTL)
		return existing.view(), nil
	}
	// Reserve a receipt for every admitted lease, so retirement never needs
	// to evict an unexpired UUID to make room.
	if len(m.leases)+len(m.retiredRequests) >= maxMountLeaseReceipts {
		return nil, p.NewProtocolError(p.CodeMountLimit, "mount lease admission history limit")
	}
	if len(m.leases) >= maxMountLeases {
		return nil, p.NewProtocolError(p.CodeMountLimit, "mount lease limit")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	l := &mountLease{id: uuid.NewString(), connectorID: r.ConnectorID, requestID: r.RequestID, root: r.RootIdentity, writable: r.Writable, expires: time.Now().Add(mountLeaseTTL), handles: make(map[string]bool)}
	m.leases[l.id] = l
	return l.view(), nil
}
func (m *mountLeasePlane) validateRenewal(ctx context.Context, root string, writable bool) error {
	// This check can touch the filesystem and the independent writer lock.
	// Never hold the global lease mutex across it: one slow volume must not
	// stall admission, close, or renewal for every other mount on this host.
	rootPayload, _ := json.Marshal(p.MountPathRequest{Path: ".", Identity: root})
	value, err := m.mount.Execute(ctx, p.OperationMountLookup, rootPayload)
	if err != nil {
		return err
	}
	metadata, ok := value.(p.MountMetadata)
	if !ok || metadata.Kind != "directory" || metadata.Identity != root {
		return leaseStale()
	}
	if writable {
		if m.writer == nil {
			return leaseStale()
		}
		if err := m.writer.ValidateAuthority(root); err != nil {
			return err
		}
	}
	return nil
}

func (m *mountLeasePlane) control(ctx context.Context, op string, raw json.RawMessage) (any, error) {
	if op == p.OperationMountLeaseOpen {
		var r p.MountLeaseOpenRequest
		if err := decodePayload(raw, &r); err != nil {
			return nil, err
		}
		return m.open(ctx, r)
	}
	var r p.MountLeaseRef
	if err := decodePayload(raw, &r); err != nil {
		return nil, err
	}
	if r.Lease == "" {
		return nil, p.NewProtocolError(p.CodeInvalidPayload, "mount lease required")
	}

	m.sweepExpired(time.Now())
	m.mu.Lock()
	l := m.leases[r.Lease]
	if op == p.OperationMountLeaseClose {
		m.mu.Unlock()
		closed, err := m.retireAndWait(r.Lease)
		return p.MountLeaseCloseResult{Closed: closed}, remoteFSError(err)
	}
	if m.closed || l == nil || l.closing {
		expired := l != nil && l.closing
		m.mu.Unlock()
		if expired {
			_, _ = m.retireAndWait(r.Lease)
		}
		return nil, leaseExpired()
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if op != p.OperationMountLeaseRenew {
		m.mu.Unlock()
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "unsupported mount lease control")
	}

	// Root and writer identities are immutable for this lease. Snapshot them,
	// release the global lock for native validation, then recheck that this
	// exact lease is still admitted before extending its deadline.
	root, writable := l.root, l.writable
	m.mu.Unlock()

	err := m.validateRenewal(ctx, root, writable)

	m.mu.Lock()
	if m.closed || m.leases[r.Lease] != l || l.closing || !time.Now().Before(l.expires) {
		retire := !m.closed && m.leases[r.Lease] == l && (l.closing || !time.Now().Before(l.expires))
		if retire {
			l.closing = true
		}
		m.mu.Unlock()
		if retire {
			_, _ = m.retireAndWait(r.Lease)
		}
		return nil, leaseExpired()
	}
	if err != nil {
		m.mu.Unlock()
		if p.ErrorCode(err) == p.CodeStaleHandle {
			_, _ = m.retireAndWait(r.Lease)
			return nil, leaseExpired()
		}
		return nil, remoteFSError(err)
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	l.expires = time.Now().Add(mountLeaseTTL)
	result := l.view()
	m.mu.Unlock()
	return result, nil
}
func leaseHandleOperation(op string) (handle, write, opening, releasing bool) {
	switch op {
	case p.OperationMountOpen:
		return false, false, true, false
	case p.OperationMountWriteOpen:
		return false, true, true, false
	case p.OperationMountReadConditional, p.OperationMountRead, p.OperationMountFstat:
		return true, false, false, false
	case p.OperationMountRelease:
		return true, false, false, true
	case p.OperationMountWriteHandle, p.OperationMountWriteRead, p.OperationMountWriteStat:
		return true, true, false, false
	case p.OperationMountWriteRelease:
		return true, true, false, true
	default:
		return false, false, false, false
	}
}
func leaseBootstrapRootLookup(op string, raw json.RawMessage) bool {
	if op != p.OperationMountLookup {
		return false
	}
	var request p.MountPathRequest
	if decodePayload(raw, &request) != nil {
		return false
	}
	return request.Path == "." && request.Identity == "" && request.ParentIdentity == ""
}

func (m *mountLeasePlane) dispatch(ctx context.Context, r p.Message, next func(context.Context, p.Message) (any, error)) (out any, err error) {
	switch r.Operation {
	case p.OperationMountLeaseOpen, p.OperationMountLeaseRenew, p.OperationMountLeaseClose:
		return m.control(ctx, r.Operation, r.Payload)
	}
	// Decode only routing fields. Existing typed request decoders ignore
	// mountLease; journal fingerprints remain independent of transport.
	var h struct {
		p.MountLeaseRef
		Handle string `json:"handle"`
	}
	if r.BinaryWrite != nil {
		h.Lease = r.BinaryWrite.Lease
		h.Handle = r.BinaryWrite.Handle
	} else if err = decodePayload(r.Payload, &h); err != nil {
		return nil, err
	}
	handle, write, opening, releasing := leaseHandleOperation(r.Operation)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, leaseExpired()
	}
	if h.Lease == "" {
		// Legacy callers keep their unscoped descriptors, but cannot use
		// a handle issued to a managed mount.
		owner := m.owners[h.Handle]
		m.mu.Unlock()
		if handle && owner != "" {
			return nil, leaseStale()
		}
		if m.requireLease && !leaseBootstrapRootLookup(r.Operation, r.Payload) {
			return nil, leaseExpired()
		}
		if p.IsMountWriteOperation(r.Operation) {
			ctx = remotefs.WithWriteScope(ctx, "unleased:"+uuid.NewString())
		}
		return next(ctx, r)
	}
	l := m.leases[h.Lease]
	if l == nil || l.closing || !time.Now().Before(l.expires) {
		if l != nil {
			l.closing = true
		}
		m.mu.Unlock()
		if l != nil {
			_, _ = m.retireAndWait(l.id)
		}
		return nil, leaseExpired()
	}
	if p.IsMountWriteOperation(r.Operation) && !l.writable {
		m.mu.Unlock()
		return nil, p.NewProtocolError(p.CodeCapabilityNotAllowed, "lease is read only")
	}
	if handle {
		kind, exists := l.handles[h.Handle]
		if !exists || kind != write || m.owners[h.Handle] != l.id {
			m.mu.Unlock()
			return nil, leaseStale()
		}
	}
	if opening {
		if len(l.handles)+l.opening >= maxLeaseHandles {
			m.mu.Unlock()
			return nil, p.NewProtocolError(p.CodeMountLimit, "mount descriptor limit")
		}
		l.opening++
	}
	l.active++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if opening {
			l.opening--
			result, ok := out.(p.MountOpenResult)
			if err == nil {
				if !ok || result.Handle == "" || m.owners[result.Handle] != "" {
					if ok && result.Handle != "" && m.owners[result.Handle] == "" {
						l.handles[result.Handle] = write
						m.owners[result.Handle] = l.id
					}
					l.closing = true
					out = nil
					err = p.NewProtocolError(p.CodeInternal, "invalid lease descriptor allocation")
				} else {
					l.handles[result.Handle] = write
					m.owners[result.Handle] = l.id
				}
			} else if ok && result.Handle != "" && m.owners[result.Handle] == "" {
				// A handler may return both an allocated descriptor and an
				// error. Track it before leaving the admission critical section;
				// lease retirement will release it even if Close itself fails.
				l.handles[result.Handle] = write
				m.owners[result.Handle] = l.id
				l.closing = true
			}
		}
		// Both underlying release paths remove the descriptor before
		// closing it. Keep tracking on failure so retirement can retry.
		if releasing && err == nil {
			delete(l.handles, h.Handle)
			delete(m.owners, h.Handle)
		}
		l.active--
		retire := l.closing || !time.Now().Before(l.expires)
		if retire {
			l.closing = true
		}
		m.mu.Unlock()
		if retire {
			_, _ = m.retireAndWait(l.id)
		}
	}()
	return next(remotefs.WithWriteScope(ctx, "lease:"+l.id), r)
}

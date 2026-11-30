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
const maxLeaseHandles = 256
const mountLeaseTTL = time.Duration(p.MountLeaseTTLMS) * time.Millisecond

type mountLease struct {
	id, root, requestID string
	writable            bool
	expires             time.Time
	active, opening     int
	closing             bool
	handles             map[string]bool // true is writable
}
type mountLeasePlane struct {
	mu     sync.Mutex
	mount  *remotefs.Authority
	writer writePlane
	leases map[string]*mountLease
	owners map[string]string
	closed bool
}

func newMountLeasePlane(a *remotefs.Authority, w writePlane) *mountLeasePlane {
	return &mountLeasePlane{mount: a, writer: w, leases: make(map[string]*mountLease), owners: make(map[string]string)}
}
func leaseExpired() error {
	return p.NewProtocolError(p.CodeMountLeaseExpired, "mount lease missing or expired before dispatch")
}
func leaseStale() error {
	return p.NewProtocolError(p.CodeStaleHandle, "descriptor does not belong to this mount lease")
}
func (l *mountLease) view() p.MountLeaseResult {
	return p.MountLeaseResult{LookupBatch: true, ConditionalRead: true, MountLeaseRef: p.MountLeaseRef{Lease: l.id}, RootIdentity: l.root, Writable: l.writable, TTLMS: p.MountLeaseTTLMS}
}
func (m *mountLeasePlane) releaseLocked(id string, write bool) error {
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
func (m *mountLeasePlane) retireLocked(l *mountLease) error {
	l.closing = true
	if l.active != 0 {
		return nil
	}
	var err error
	for id, write := range l.handles {
		err = errors.Join(err, m.releaseLocked(id, write))
		delete(m.owners, id)
		delete(l.handles, id)
	}
	delete(m.leases, l.id)
	return err
}
func (m *mountLeasePlane) sweepLocked(now time.Time) {
	for _, l := range m.leases {
		if l.closing || !now.Before(l.expires) {
			_ = m.retireLocked(l)
		}
	}
}
func (m *mountLeasePlane) reapLoop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			m.mu.Lock()
			m.sweepLocked(now)
			m.mu.Unlock()
		}
	}
}

// Close runs after request workers drain and before their backing planes
// are reset. A new Connector starts a new lease generation by construction.
func (m *mountLeasePlane) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, l := range m.leases {
		_ = m.retireLocked(l)
	}
}
func (m *mountLeasePlane) open(ctx context.Context, r p.MountLeaseOpenRequest) (any, error) {
	requestID, parseErr := uuid.Parse(r.RequestID)
	if parseErr != nil || requestID == uuid.Nil || requestID.String() != r.RequestID {
		return nil, p.NewProtocolError(p.CodeInvalidPayload, "canonical mount lease request UUID required")
	}
	if m.mount == nil || r.RootIdentity == "" || len(r.RootIdentity) > 256 {
		return nil, p.NewProtocolError(p.CodeInvalidPayload, "mount root identity required")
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, leaseExpired()
	}
	m.sweepLocked(time.Now())
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	for _, existing := range m.leases {
		if existing.requestID != r.RequestID {
			continue
		}
		if existing.closing {
			return nil, leaseExpired()
		}
		if existing.root != r.RootIdentity || existing.writable != r.Writable {
			return nil, p.NewProtocolError(p.CodeVersionConflict, "mount lease request scope differs")
		}
		existing.expires = time.Now().Add(mountLeaseTTL)
		return existing.view(), nil
	}
	if len(m.leases) >= maxMountLeases {
		return nil, p.NewProtocolError(p.CodeMountLimit, "mount lease limit")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	l := &mountLease{id: uuid.NewString(), requestID: r.RequestID, root: r.RootIdentity, writable: r.Writable, expires: time.Now().Add(mountLeaseTTL), handles: make(map[string]bool)}
	m.leases[l.id] = l
	return l.view(), nil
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(time.Now())
	l := m.leases[r.Lease]
	if op == p.OperationMountLeaseClose {
		if l == nil {
			return p.MountLeaseCloseResult{Closed: true}, nil
		}
		err := m.retireLocked(l)
		return p.MountLeaseCloseResult{Closed: l.active == 0}, remoteFSError(err)
	}
	if m.closed || l == nil || l.closing {
		return nil, leaseExpired()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.expires = time.Now().Add(mountLeaseTTL)
	return l.view(), nil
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
	if err = decodePayload(r.Payload, &h); err != nil {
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
		return next(ctx, r)
	}
	l := m.leases[h.Lease]
	if l == nil || l.closing || !time.Now().Before(l.expires) {
		if l != nil {
			_ = m.retireLocked(l)
		}
		m.mu.Unlock()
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
		defer m.mu.Unlock()
		if opening {
			l.opening--
			if err == nil {
				result, ok := out.(p.MountOpenResult)
				if !ok || result.Handle == "" || m.owners[result.Handle] != "" {
					out = nil
					err = p.NewProtocolError(p.CodeInternal, "invalid lease descriptor allocation")
				} else {
					l.handles[result.Handle] = write
					m.owners[result.Handle] = l.id
				}
			}
		}
		// Both underlying release paths remove the descriptor before
		// closing it. Keep tracking on failure so retirement can retry.
		if releasing && err == nil {
			delete(l.handles, h.Handle)
			delete(m.owners, h.Handle)
		}
		l.active--
		if l.closing || !time.Now().Before(l.expires) {
			_ = m.retireLocked(l)
		}
	}()
	return next(ctx, r)
}

package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const leaseTestConnectorID = "test-connector"

func newLeaseTestPlane(t *testing.T) (*mountLeasePlane, *remotefs.Authority, string, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte("lease-bound data"), 0600); err != nil {
		t.Fatal(err)
	}
	authority, err := remotefs.NewAuthority(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(authority.Close)
	raw, _ := json.Marshal(p.MountPathRequest{Path: "."})
	value, err := authority.Execute(context.Background(), p.OperationMountLookup, raw)
	if err != nil {
		t.Fatal(err)
	}
	metadata, ok := value.(p.MountMetadata)
	if !ok || metadata.Identity == "" {
		t.Fatalf("root lookup returned %#v", value)
	}
	return newMountLeasePlane(authority, newLeaseTestWriter(), leaseTestConnectorID, true), authority, metadata.Identity, root
}

func openTestLease(t *testing.T, plane *mountLeasePlane, root string) p.MountLeaseResult {
	t.Helper()
	value, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := value.(p.MountLeaseResult)
	if !ok || result.Lease == "" {
		t.Fatalf("open returned %#v", value)
	}
	return result
}

func dispatchAuthority(plane *mountLeasePlane, authority *remotefs.Authority, operation string, payload any) (any, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return plane.dispatch(context.Background(), p.Message{Operation: operation, Payload: raw},
		func(ctx context.Context, request p.Message) (any, error) {
			return authority.Execute(ctx, request.Operation, request.Payload)
		})
}

func TestMountLeaseOpenIsIdempotentAndScopeBound(t *testing.T) {
	plane, authority, root, _ := newLeaseTestPlane(t)
	requestID := uuid.NewString()
	request := p.MountLeaseOpenRequest{RequestID: requestID, ConnectorID: leaseTestConnectorID, RootIdentity: root}
	first, err := plane.open(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	second, err := plane.open(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	a := first.(p.MountLeaseResult)
	b := second.(p.MountLeaseResult)
	if a.Lease != b.Lease {
		t.Fatalf("idempotent open changed lease: %q != %q", a.Lease, b.Lease)
	}
	if a.ConnectorID != leaseTestConnectorID {
		t.Fatalf("lease connector identity = %q, want %q", a.ConnectorID, leaseTestConnectorID)
	}
	_, err = plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: "replacement-connector", RootIdentity: root,
	})
	if p.ErrorCode(err) != p.CodeStaleHandle {
		t.Fatalf("replacement connector open error = %v, want stale handle", err)
	}

	_, err = plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: requestID, ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if p.ErrorCode(err) != p.CodeVersionConflict {
		t.Fatalf("scope change error = %v, want version conflict", err)
	}

	opened, err := dispatchAuthority(plane, authority, p.OperationMountOpen, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{p.MountLeaseRef{Lease: a.Lease}, p.MountPathRequest{Path: "sample.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened.(p.MountOpenResult).Handle

	// A descriptor issued under one lease cannot be used without that lease
	// or under another lease, even though the underlying authority knows it.
	other := openTestLease(t, plane, root)
	for _, lease := range []string{"", other.Lease} {
		_, err = dispatchAuthority(plane, authority, p.OperationMountFstat, struct {
			p.MountLeaseRef
			p.MountHandleRequest
		}{p.MountLeaseRef{Lease: lease}, p.MountHandleRequest{Handle: handle}})
		if p.ErrorCode(err) != p.CodeStaleHandle {
			t.Fatalf("fstat with lease %q error = %v, want stale handle", lease, err)
		}
	}

	_, err = dispatchAuthority(plane, authority, p.OperationMountFstat, struct {
		p.MountLeaseRef
		p.MountHandleRequest
	}{p.MountLeaseRef{Lease: a.Lease}, p.MountHandleRequest{Handle: handle}})
	if err != nil {
		t.Fatalf("owning lease could not use its descriptor: %v", err)
	}

	raw, _ := json.Marshal(p.MountLeaseRef{Lease: a.Lease})
	closed, err := plane.control(context.Background(), p.OperationMountLeaseClose, raw)
	if err != nil || !closed.(p.MountLeaseCloseResult).Closed {
		t.Fatalf("close = %#v, %v", closed, err)
	}
	_, err = authority.Execute(context.Background(), p.OperationMountFstat, mustJSON(p.MountHandleRequest{Handle: handle}))
	if p.ErrorCode(err) != p.CodeStaleHandle {
		t.Fatalf("descriptor survived lease close: %v", err)
	}
}

func TestMountLeaseCloseDrainsActiveDispatchBeforeReleasingHandles(t *testing.T) {
	plane, authority, root, _ := newLeaseTestPlane(t)
	lease := openTestLease(t, plane, root)
	opened, err := dispatchAuthority(plane, authority, p.OperationMountOpen, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountPathRequest{Path: "sample.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened.(p.MountOpenResult).Handle

	entered := make(chan struct{})
	resume := make(chan struct{})
	done := make(chan error, 1)
	raw, _ := json.Marshal(struct {
		p.MountLeaseRef
		p.MountHandleRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountHandleRequest{Handle: handle}})
	go func() {
		_, callErr := plane.dispatch(context.Background(), p.Message{Operation: p.OperationMountFstat, Payload: raw},
			func(ctx context.Context, request p.Message) (any, error) {
				close(entered)
				<-resume
				return authority.Execute(ctx, request.Operation, request.Payload)
			})
		done <- callErr
	}()
	<-entered

	closeRaw, _ := json.Marshal(p.MountLeaseRef{Lease: lease.Lease})
	result, err := plane.control(context.Background(), p.OperationMountLeaseClose, closeRaw)
	if err != nil {
		t.Fatal(err)
	}
	if result.(p.MountLeaseCloseResult).Closed {
		t.Fatal("close reported complete while a dispatch was active")
	}
	if _, err = plane.control(context.Background(), p.OperationMountLeaseRenew, closeRaw); p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("renew during close error = %v, want lease expired", err)
	}

	close(resume)
	if err = <-done; err != nil {
		t.Fatalf("already-admitted dispatch did not drain: %v", err)
	}
	_, err = authority.Execute(context.Background(), p.OperationMountFstat, mustJSON(p.MountHandleRequest{Handle: handle}))
	if p.ErrorCode(err) != p.CodeStaleHandle {
		t.Fatalf("handle was not released after active dispatch drained: %v", err)
	}
}

func TestMountLeaseExpiryReapsHandlesAndRejectsRenewal(t *testing.T) {
	plane, authority, root, _ := newLeaseTestPlane(t)
	lease := openTestLease(t, plane, root)
	opened, err := dispatchAuthority(plane, authority, p.OperationMountOpen, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountPathRequest{Path: "sample.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened.(p.MountOpenResult).Handle

	plane.mu.Lock()
	plane.leases[lease.Lease].expires = time.Now().Add(-time.Second)
	plane.mu.Unlock()

	raw, _ := json.Marshal(p.MountLeaseRef{Lease: lease.Lease})
	_, err = plane.control(context.Background(), p.OperationMountLeaseRenew, raw)
	if p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("renew expired lease error = %v, want lease expired", err)
	}
	_, err = authority.Execute(context.Background(), p.OperationMountFstat, mustJSON(p.MountHandleRequest{Handle: handle}))
	if p.ErrorCode(err) != p.CodeStaleHandle {
		t.Fatalf("expired lease left descriptor open: %v", err)
	}
}

func mustJSON(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestMountLeaseClosedPlaneReapsHandlesAndRejectsNewLease(t *testing.T) {
	plane, authority, root, _ := newLeaseTestPlane(t)
	lease := openTestLease(t, plane, root)
	opened, err := dispatchAuthority(plane, authority, p.OperationMountOpen, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountPathRequest{Path: "sample.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened.(p.MountOpenResult).Handle

	plane.Close()
	_, err = authority.Execute(context.Background(), p.OperationMountFstat, mustJSON(p.MountHandleRequest{Handle: handle}))
	if p.ErrorCode(err) != p.CodeStaleHandle {
		t.Fatalf("connector close left descriptor open: %v", err)
	}
	_, err = plane.open(context.Background(), p.MountLeaseOpenRequest{RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root})
	if p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("open after connector close error = %v, want lease expired", err)
	}
}

func TestMountLeaseRenewInvalidatesReplacedRoot(t *testing.T) {
	plane, authority, rootIdentity, rootPath := newLeaseTestPlane(t)
	lease := openTestLease(t, plane, rootIdentity)
	opened, err := dispatchAuthority(plane, authority, p.OperationMountOpen, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountPathRequest{Path: "sample.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened.(p.MountOpenResult).Handle

	// Replace the path while the authority still pins the original directory.
	// A heartbeat must not extend a lease whose root identity is no longer live.
	oldPath := rootPath + ".replaced"
	if err := os.Rename(rootPath, oldPath); err != nil {
		// Windows deliberately pins the root without FILE_SHARE_DELETE;
		// the replacement attack is rejected by the OS before renewal.
		t.Skipf("platform prevents replacing an open authority root: %v", err)
	}
	if err := os.Mkdir(rootPath, 0700); err != nil {
		t.Fatal(err)
	}

	raw := mustJSON(p.MountLeaseRef{Lease: lease.Lease})
	_, err = plane.control(context.Background(), p.OperationMountLeaseRenew, raw)
	if p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("renew after root replacement error = %v, want lease expired", err)
	}
	_, err = authority.Execute(context.Background(), p.OperationMountFstat, mustJSON(p.MountHandleRequest{Handle: handle}))
	if p.ErrorCode(err) != p.CodeStaleHandle {
		t.Fatalf("replaced root lease left descriptor open: %v", err)
	}
}

type leaseTestWriter struct {
	handles        map[string]struct{}
	closeCount     int
	stale          bool
	releaseErr     error
	releaseStarted chan struct{}
	releaseResume  chan struct{}
}

func newLeaseTestWriter() *leaseTestWriter {
	return &leaseTestWriter{handles: make(map[string]struct{})}
}
func (w *leaseTestWriter) Close() error {
	w.closeCount++
	return nil
}
func (w *leaseTestWriter) ValidateAuthority(identity string) error {
	if identity == "" || w.stale {
		return p.NewProtocolError(p.CodeStaleHandle, "write root is stale")
	}
	return nil
}
func (w *leaseTestWriter) ResetSession() error              { return nil }
func (w *leaseTestWriter) WriteReady(context.Context) error { return nil }
func (w *leaseTestWriter) WriteFeatures() []string          { return nil }
func (w *leaseTestWriter) MutationOutcome(context.Context, p.MountMutationOutcomeRequest) (p.MutationResult, error) {
	return p.MutationResult{}, nil
}
func (w *leaseTestWriter) Execute(context.Context, p.MutationRequest) (p.MutationResult, error) {
	return p.MutationResult{}, nil
}
func (w *leaseTestWriter) OpenWritable(context.Context, p.MountWriteOpenRequest) (p.MountOpenResult, error) {
	id := uuid.NewString()
	w.handles[id] = struct{}{}
	return p.MountOpenResult{Handle: id}, nil
}
func (w *leaseTestWriter) WriteHandle(context.Context, p.MountWriteHandleRequest) (p.MutationResult, error) {
	return p.MutationResult{}, nil
}
func (w *leaseTestWriter) ReadWriteHandle(context.Context, p.MountReadRequest) (p.RemoteFSReadResult, error) {
	return p.RemoteFSReadResult{}, nil
}
func (w *leaseTestWriter) StatWriteHandle(context.Context, p.MountHandleRequest) (p.MountMetadata, error) {
	return p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file"}}, nil
}
func (w *leaseTestWriter) ReleaseWriteHandle(request p.MountHandleRequest) error {
	if w.releaseStarted != nil {
		select {
		case <-w.releaseStarted:
		default:
			close(w.releaseStarted)
		}
		<-w.releaseResume
	}
	if w.releaseErr != nil {
		return w.releaseErr
	}
	if _, ok := w.handles[request.Handle]; !ok {
		return p.NewProtocolError(p.CodeStaleHandle, "write handle missing")
	}
	delete(w.handles, request.Handle)
	return nil
}

func TestMountLeaseWriteHandlesAreScopedAndReaped(t *testing.T) {
	rootPath := t.TempDir()
	authority, err := remotefs.NewAuthority(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(authority.Close)
	rootRaw := mustJSON(p.MountPathRequest{Path: "."})
	value, err := authority.Execute(context.Background(), p.OperationMountLookup, rootRaw)
	if err != nil {
		t.Fatal(err)
	}
	root := value.(p.MountMetadata).Identity
	writer := newLeaseTestWriter()
	plane := newMountLeasePlane(authority, writer, leaseTestConnectorID, true)
	opened, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := opened.(p.MountLeaseResult)

	openRaw := mustJSON(struct {
		p.MountLeaseRef
		p.MountWriteOpenRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountWriteOpenRequest{}})
	value, err = plane.dispatch(context.Background(), p.Message{Operation: p.OperationMountWriteOpen, Payload: openRaw},
		func(ctx context.Context, request p.Message) (any, error) {
			var in p.MountWriteOpenRequest
			if err := decodePayload(request.Payload, &in); err != nil {
				return nil, err
			}
			return writer.OpenWritable(ctx, in)
		})
	if err != nil {
		t.Fatal(err)
	}
	handle := value.(p.MountOpenResult).Handle

	otherValue, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	other := otherValue.(p.MountLeaseResult)
	for _, leaseID := range []string{"", other.Lease} {
		raw := mustJSON(struct {
			p.MountLeaseRef
			p.MountHandleRequest
		}{p.MountLeaseRef{Lease: leaseID}, p.MountHandleRequest{Handle: handle}})
		_, err = plane.dispatch(context.Background(), p.Message{Operation: p.OperationMountWriteStat, Payload: raw},
			func(ctx context.Context, request p.Message) (any, error) {
				var in p.MountHandleRequest
				if err := decodePayload(request.Payload, &in); err != nil {
					return nil, err
				}
				return writer.StatWriteHandle(ctx, in)
			})
		if p.ErrorCode(err) != p.CodeStaleHandle {
			t.Fatalf("write stat with lease %q error = %v, want stale handle", leaseID, err)
		}
	}

	raw := mustJSON(p.MountLeaseRef{Lease: lease.Lease})
	if _, err := plane.control(context.Background(), p.OperationMountLeaseClose, raw); err != nil {
		t.Fatal(err)
	}
	if len(writer.handles) != 0 {
		t.Fatalf("lease close leaked %d write handles", len(writer.handles))
	}
}

func TestMountLeaseRenewInvalidatesStaleWriteAuthority(t *testing.T) {
	rootPath := t.TempDir()
	authority, err := remotefs.NewAuthority(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(authority.Close)
	root := ""
	value, err := authority.Execute(context.Background(), p.OperationMountLookup, mustJSON(p.MountPathRequest{Path: "."}))
	if err != nil {
		t.Fatal(err)
	}
	root = value.(p.MountMetadata).Identity
	writer := newLeaseTestWriter()
	plane := newMountLeasePlane(authority, writer, leaseTestConnectorID, true)
	value, err = plane.open(context.Background(), p.MountLeaseOpenRequest{RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	openRaw := mustJSON(struct {
		p.MountLeaseRef
		p.MountWriteOpenRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountWriteOpenRequest{}})
	value, err = plane.dispatch(context.Background(), p.Message{Operation: p.OperationMountWriteOpen, Payload: openRaw}, func(ctx context.Context, request p.Message) (any, error) {
		return writer.OpenWritable(ctx, p.MountWriteOpenRequest{})
	})
	if err != nil {
		t.Fatal(err)
	}
	if value.(p.MountOpenResult).Handle == "" || len(writer.handles) != 1 {
		t.Fatalf("write descriptor was not tracked: %#v", value)
	}

	writer.stale = true
	raw := mustJSON(p.MountLeaseRef{Lease: lease.Lease})
	_, err = plane.control(context.Background(), p.OperationMountLeaseRenew, raw)
	if p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("renew stale write authority error = %v, want lease expired", err)
	}
	if len(writer.handles) != 0 {
		t.Fatalf("stale write authority left %d descriptors open", len(writer.handles))
	}
}

func TestMountLeaseRenewExtendsLiveRoot(t *testing.T) {
	plane, _, root, _ := newLeaseTestPlane(t)
	value, err := plane.open(context.Background(), p.MountLeaseOpenRequest{RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	before := time.Now().Add(time.Second)
	plane.mu.Lock()
	plane.leases[lease.Lease].expires = before
	plane.mu.Unlock()

	raw := mustJSON(p.MountLeaseRef{Lease: lease.Lease})
	value, err = plane.control(context.Background(), p.OperationMountLeaseRenew, raw)
	if err != nil {
		t.Fatal(err)
	}
	result := value.(p.MountLeaseResult)
	if result.Lease != lease.Lease || result.TTLMS != p.MountLeaseTTLMS || !result.Writable {
		t.Fatalf("renew response = %#v", result)
	}
	plane.mu.Lock()
	after := plane.leases[lease.Lease].expires
	plane.mu.Unlock()
	if !after.After(before) {
		t.Fatalf("renew did not extend expiry: before=%s after=%s", before, after)
	}
}

func TestRequiredLeasePolicyBlocksUnscopedMountOperations(t *testing.T) {
	plane, authority, root, _ := newLeaseTestPlane(t)

	// One metadata-only root lookup is allowed to bootstrap the root identity
	// needed by MountLeaseOpen. No other unscoped mount operation is admitted.
	if _, err := dispatchAuthority(plane, authority, p.OperationMountLookup, p.MountPathRequest{Path: "."}); err != nil {
		t.Fatalf("bootstrap root lookup failed: %v", err)
	}
	for _, operation := range []string{p.OperationMountLookup, p.OperationMountList, p.OperationMountWriteStatus} {
		payload := any(p.MountPathRequest{Path: "sample.txt"})
		if operation == p.OperationMountWriteStatus {
			payload = struct{}{}
		}
		if _, err := dispatchAuthority(plane, authority, operation, payload); p.ErrorCode(err) != p.CodeMountLeaseExpired {
			t.Fatalf("unscoped %s error = %v, want lease expired", operation, err)
		}
	}

	lease := openTestLease(t, plane, root)
	if _, err := dispatchAuthority(plane, authority, p.OperationMountLookup, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountPathRequest{Path: ".", Identity: root}}); err != nil {
		t.Fatalf("leased lookup failed: %v", err)
	}
}

func openLeaseTestWriteHandle(t *testing.T, plane *mountLeasePlane, writer *leaseTestWriter, lease string) string {
	t.Helper()
	raw := mustJSON(struct {
		p.MountLeaseRef
		p.MountWriteOpenRequest
	}{p.MountLeaseRef{Lease: lease}, p.MountWriteOpenRequest{}})
	value, err := plane.dispatch(context.Background(), p.Message{Operation: p.OperationMountWriteOpen, Payload: raw},
		func(ctx context.Context, request p.Message) (any, error) {
			return writer.OpenWritable(ctx, p.MountWriteOpenRequest{})
		})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := value.(p.MountOpenResult)
	if !ok || result.Handle == "" {
		t.Fatalf("write open returned %#v", value)
	}
	return result.Handle
}

func TestMountLeaseRetirementRetainsFailedHandleForRetry(t *testing.T) {
	plane, _, root, _ := newLeaseTestPlane(t)
	writer := plane.writer.(*leaseTestWriter)
	value, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	handle := openLeaseTestWriteHandle(t, plane, writer, lease.Lease)

	writer.releaseErr = errors.New("transient descriptor close failure")
	closed, err := plane.retire(lease.Lease)
	if closed || err == nil {
		t.Fatalf("retire after close failure = closed %v, err %v", closed, err)
	}
	plane.mu.Lock()
	current := plane.leases[lease.Lease]
	_, tracked := current.handles[handle]
	owner := plane.owners[handle]
	plane.mu.Unlock()
	if !tracked || owner != lease.Lease {
		t.Fatal("failed descriptor release was removed from lease ownership")
	}

	writer.releaseErr = nil
	closed, err = plane.retire(lease.Lease)
	if err != nil || !closed {
		t.Fatalf("retry retirement = closed %v, err %v", closed, err)
	}
	if len(writer.handles) != 0 {
		t.Fatalf("retry retirement left %d writer handles", len(writer.handles))
	}
}

func TestSlowLeaseRetirementDoesNotBlockOtherLeaseAdmission(t *testing.T) {
	plane, _, root, _ := newLeaseTestPlane(t)
	writer := plane.writer.(*leaseTestWriter)
	value, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	openLeaseTestWriteHandle(t, plane, writer, lease.Lease)

	writer.releaseStarted = make(chan struct{})
	writer.releaseResume = make(chan struct{})
	retired := make(chan error, 1)
	go func() {
		_, err := plane.retire(lease.Lease)
		retired <- err
	}()
	select {
	case <-writer.releaseStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("descriptor release did not start")
	}

	admitted := make(chan error, 1)
	go func() {
		_, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
			RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root,
		})
		admitted <- err
	}()
	select {
	case err := <-admitted:
		if err != nil {
			t.Fatalf("unrelated lease admission failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(writer.releaseResume)
		t.Fatal("slow descriptor release blocked unrelated lease admission")
	}
	close(writer.releaseResume)
	if err := <-retired; err != nil {
		t.Fatalf("retirement failed: %v", err)
	}
}

func TestMountLeaseFailedOpenTracksAndReapsAllocatedDescriptor(t *testing.T) {
	plane, _, root, _ := newLeaseTestPlane(t)
	writer := plane.writer.(*leaseTestWriter)
	value, err := plane.open(context.Background(), p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	raw := mustJSON(struct {
		p.MountLeaseRef
		p.MountWriteOpenRequest
	}{p.MountLeaseRef{Lease: lease.Lease}, p.MountWriteOpenRequest{}})
	_, err = plane.dispatch(context.Background(), p.Message{
		Operation: p.OperationMountWriteOpen,
		Payload:   raw,
	}, func(ctx context.Context, request p.Message) (any, error) {
		result, openErr := writer.OpenWritable(ctx, p.MountWriteOpenRequest{})
		if openErr != nil {
			return nil, openErr
		}
		return result, errors.New("simulated post-allocation response failure")
	})
	if err == nil {
		t.Fatal("failed open unexpectedly succeeded")
	}
	if len(writer.handles) != 0 {
		t.Fatalf("failed open leaked %d writable handles", len(writer.handles))
	}
	plane.mu.Lock()
	remaining := plane.leases[lease.Lease]
	plane.mu.Unlock()
	if remaining != nil {
		t.Fatal("failed open did not retire the lease containing an ambiguous descriptor")
	}
}

func TestConnectorCloseBeforeServeCleansPlanesExactlyOnce(t *testing.T) {
	plane, authority, root, _ := newLeaseTestPlane(t)
	writer := plane.writer.(*leaseTestWriter)
	connector := &Connector{
		mount: authority, mountLeases: plane, writePlane: writer,
	}
	if err := connector.Close(); err != nil {
		t.Fatalf("first connector close: %v", err)
	}
	if err := connector.Close(); err != nil {
		t.Fatalf("repeated connector close: %v", err)
	}
	plane.mu.Lock()
	closed := plane.closed
	plane.mu.Unlock()
	if !closed {
		t.Fatal("connector close did not close its lease plane")
	}
	if writer.closeCount != 1 {
		t.Fatalf("writer close count = %d, want exactly one", writer.closeCount)
	}
	_ = root
}

func TestRetiredMountLeaseRequestCannotBeRecreated(t *testing.T) {
	plane, _, root, _ := newLeaseTestPlane(t)
	ctx := context.Background()
	request := p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root,
	}
	value, err := plane.open(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	closed, err := plane.retire(lease.Lease)
	if err != nil || !closed {
		t.Fatalf("retirement = %v, %v", closed, err)
	}
	if _, err := plane.open(ctx, request); p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("late duplicate admission = %v, want expired", err)
	}
	request.RequestID = uuid.NewString()
	value, err = plane.open(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if value.(p.MountLeaseResult).Lease == lease.Lease {
		t.Fatal("fresh admission reused retired lease")
	}
}

func TestExpiredMountLeaseCleanupDoesNotBlockFreshAdmission(t *testing.T) {
	plane, _, root, _ := newLeaseTestPlane(t)
	writer := plane.writer.(*leaseTestWriter)
	ctx := context.Background()
	value, err := plane.open(ctx, p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := value.(p.MountLeaseResult)
	openLeaseTestWriteHandle(t, plane, writer, lease.Lease)
	writer.releaseStarted = make(chan struct{})
	writer.releaseResume = make(chan struct{})
	defer close(writer.releaseResume)

	plane.mu.Lock()
	plane.leases[lease.Lease].expires = time.Now().Add(-time.Second)
	plane.mu.Unlock()
	admitted := make(chan error, 1)
	go func() {
		_, err := plane.open(ctx, p.MountLeaseOpenRequest{
			RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID, RootIdentity: root,
		})
		admitted <- err
	}()
	select {
	case err := <-admitted:
		if err != nil {
			t.Fatal(err)
		}
	case <-writer.releaseStarted:
		t.Fatal("admission entered expired descriptor cleanup")
	case <-time.After(2 * time.Second):
		t.Fatal("admission blocked on expired lease")
	}
	plane.mu.Lock()
	closing := plane.leases[lease.Lease] != nil && plane.leases[lease.Lease].closing
	plane.mu.Unlock()
	if !closing {
		t.Fatal("expired lease not fenced")
	}
}

func TestMountLeaseReceiptHistoryPrunesOnlyExpiredEntries(t *testing.T) {
	plane, _, _, _ := newLeaseTestPlane(t)
	now := time.Now()
	oldID, liveID := uuid.NewString(), uuid.NewString()
	plane.mu.Lock()
	plane.retiredRequests[oldID] = now.Add(-time.Second)
	plane.retiredRequests[liveID] = now.Add(mountLeaseReceiptTTL)
	plane.mu.Unlock()
	plane.sweepExpired(now)
	plane.mu.Lock()
	defer plane.mu.Unlock()
	if _, ok := plane.retiredRequests[oldID]; ok {
		t.Fatal("expired receipt retained")
	}
	if _, ok := plane.retiredRequests[liveID]; !ok {
		t.Fatal("live receipt evicted")
	}
}

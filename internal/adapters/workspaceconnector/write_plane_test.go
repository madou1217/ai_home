package workspaceconnector

import (
	"context"
	"testing"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type outcomeDispatchWriter struct {
	*leaseTestWriter
	request p.MountMutationOutcomeRequest
	result  p.MutationResult
	calls   int
}

func (w *outcomeDispatchWriter) MutationOutcome(_ context.Context, request p.MountMutationOutcomeRequest) (p.MutationResult, error) {
	w.calls++
	w.request = request
	return w.result, nil
}

func TestMutationOutcomeDispatchRequiresWritableMountLease(t *testing.T) {
	ctx := context.Background()
	plane, _, rootIdentity, _ := newLeaseTestPlane(t)
	writer := &outcomeDispatchWriter{
		leaseTestWriter: newLeaseTestWriter(),
		result:          p.MutationResult{ID: uuid.NewString(), State: "committed", Written: 12},
	}
	plane.writer = writer
	t.Cleanup(func() {
		_ = plane.Close()
		_ = writer.Close()
	})

	openLease := func(writable bool) string {
		t.Helper()
		value, err := plane.open(ctx, p.MountLeaseOpenRequest{
			RequestID: uuid.NewString(), ConnectorID: leaseTestConnectorID,
			RootIdentity: rootIdentity, Writable: writable,
		})
		if err != nil {
			t.Fatalf("open writable=%v lease: %v", writable, err)
		}
		lease, ok := value.(p.MountLeaseResult)
		if !ok || lease.Lease == "" {
			t.Fatalf("open writable=%v returned %#v", writable, value)
		}
		return lease.Lease
	}

	id := uuid.NewString()
	writer.result.ID = id
	next := func(ctx context.Context, request p.Message) (any, error) {
		return dispatchWritePlane(ctx, writer, request)
	}
	payload := func(lease string) p.Message {
		return p.Message{
			Operation: p.OperationMountMutationOutcome,
			Payload: mustJSON(struct {
				p.MountLeaseRef
				p.MountMutationOutcomeRequest
			}{
				MountLeaseRef:               p.MountLeaseRef{Lease: lease},
				MountMutationOutcomeRequest: p.MountMutationOutcomeRequest{ID: id},
			}),
		}
	}

	writableLease := openLease(true)
	value, err := plane.dispatch(ctx, payload(writableLease), next)
	if err != nil {
		t.Fatalf("mutation outcome through writable lease: %v", err)
	}
	outcome, ok := value.(p.MutationResult)
	if !ok || outcome.ID != id || outcome.State != "committed" || outcome.Written != 12 {
		t.Fatalf("mutation outcome = %#v, want the persisted committed receipt", value)
	}
	if writer.calls != 1 || writer.request.ID != id {
		t.Fatalf("writer calls=%d request=%+v, want exactly one call for %s", writer.calls, writer.request, id)
	}

	readOnlyLease := openLease(false)
	if _, err = plane.dispatch(ctx, payload(readOnlyLease), next); p.ErrorCode(err) != p.CodeCapabilityNotAllowed {
		t.Fatalf("mutation outcome through read-only lease = %v, want capability denied", err)
	}
	if writer.calls != 1 {
		t.Fatalf("read-only lease reached the write plane: calls=%d", writer.calls)
	}

	withoutLease := p.Message{
		Operation: p.OperationMountMutationOutcome,
		Payload:   mustJSON(p.MountMutationOutcomeRequest{ID: id}),
	}
	if _, err = plane.dispatch(ctx, withoutLease, next); p.ErrorCode(err) != p.CodeMountLeaseExpired {
		t.Fatalf("mutation outcome without a lease = %v, want lease expired", err)
	}
	if writer.calls != 1 {
		t.Fatalf("unleased request reached the write plane: calls=%d", writer.calls)
	}
}

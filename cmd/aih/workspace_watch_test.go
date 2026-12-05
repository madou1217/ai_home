package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type fakeWorkspaceWatchClient struct {
	authority   p.AuthorityView
	calls       []string
	root        p.MountMetadata
	opened      p.MountLeaseResult
	renewed     p.MountLeaseResult
	closed      bool
	closeAfter  int
	closeCalls  int
	closeErrors int
}

func (c *fakeWorkspaceWatchClient) InspectAuthority(_ context.Context, workspace string) (p.AuthorityView, error) {
	c.calls = append(c.calls, "inspect")
	c.authority.WorkspaceID = workspace
	return c.authority, nil
}

func (c *fakeWorkspaceWatchClient) MountRead(_ context.Context, workspace, operation string, input, output any) error {
	c.calls = append(c.calls, operation)
	switch operation {
	case p.OperationMountLookup:
		*output.(*p.MountMetadata) = c.root
	case p.OperationMountLeaseOpen:
		request := input.(p.MountLeaseOpenRequest)
		if request.Writable {
			panic("watch must open a read-only lease")
		}
		*output.(*p.MountLeaseResult) = c.opened
	case p.OperationMountLeaseRenew:
		*output.(*p.MountLeaseResult) = c.renewed
	case p.OperationMountLeaseClose:
		c.closeCalls++
		if c.closeCalls <= c.closeErrors {
			return context.DeadlineExceeded
		}
		closed := c.closed && c.closeCalls > c.closeAfter
		*output.(*p.MountLeaseCloseResult) = p.MountLeaseCloseResult{Closed: closed}
	case p.OperationMountWatch:
		return nil
	default:
		panic("unexpected operation: " + operation)
	}
	return nil
}

func watchCapabilities(requireLease bool) p.Capabilities {
	return p.NormalizeCapabilities(p.Capabilities{
		MountWatch: true, MountLeaseProtocol: requireLease, MountLeaseRequired: requireLease,
		RemoteFSMount: true, RemoteFSRead: true, ReadFile: true, ListDirectory: true,
	})
}

func TestOpenWorkspaceWatchLeaseUsesReadOnlyManagedLease(t *testing.T) {
	leaseID := uuid.NewString()
	client := &fakeWorkspaceWatchClient{
		authority: p.AuthorityView{ConnectorID: "connector", SessionID: "session", Capabilities: watchCapabilities(true)},
		root:      p.MountMetadata{RemoteFSMetadata: p.RemoteFSMetadata{Kind: "directory"}, Identity: "root-identity"},
		opened: p.MountLeaseResult{
			MountLeaseRef: p.MountLeaseRef{Lease: leaseID}, ConnectorID: "connector",
			RootIdentity: "root-identity", Writable: false, TTLMS: p.MountLeaseTTLMS,
		},
		renewed: p.MountLeaseResult{
			MountLeaseRef: p.MountLeaseRef{Lease: leaseID}, ConnectorID: "connector",
			RootIdentity: "root-identity", Writable: false, TTLMS: p.MountLeaseTTLMS,
		},
		closed: true,
	}
	lease, err := openWorkspaceWatchLease(context.Background(), client, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if lease.ref.Lease != leaseID {
		t.Fatalf("lease = %q, want %q", lease.ref.Lease, leaseID)
	}
	var request map[string]any
	raw, err := json.Marshal(lease.request(p.MountWatchRequest{Generation: "g1", After: 7, WaitMS: 2000}))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	if request["mountLease"] != leaseID || request["generation"] != "g1" || request["after"] != float64(7) {
		t.Fatalf("watch request omitted lease/cursor: %s", raw)
	}
	lease.renewedAt = time.Now().Add(-11 * time.Second)
	if err := lease.renewIfNeeded(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := lease.close(); err != nil {
		t.Fatal(err)
	}
	want := []string{"inspect", p.OperationMountLookup, p.OperationMountLeaseOpen, p.OperationMountLeaseRenew, p.OperationMountLeaseClose}
	if len(client.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", client.calls, want)
	}
	for i := range want {
		if client.calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", client.calls, want)
		}
	}
}

func TestOpenWorkspaceWatchLeaseKeepsLegacyUnleasedPath(t *testing.T) {
	client := &fakeWorkspaceWatchClient{
		authority: p.AuthorityView{ConnectorID: "connector", SessionID: "session", Capabilities: watchCapabilities(false)},
	}
	lease, err := openWorkspaceWatchLease(context.Background(), client, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if lease.ref.Lease != "" {
		t.Fatalf("legacy workspace unexpectedly received a lease: %q", lease.ref.Lease)
	}
	if _, ok := lease.request(p.MountWatchRequest{}).(p.MountWatchRequest); !ok {
		t.Fatal("legacy watch request should retain its original wire shape")
	}
	if len(client.calls) != 1 || client.calls[0] != "inspect" {
		t.Fatalf("unexpected legacy lease calls: %v", client.calls)
	}
}

func TestWorkspaceWatchLeaseCloseRetriesUntilConfirmed(t *testing.T) {
	client := &fakeWorkspaceWatchClient{closed: true, closeAfter: 2}
	lease := &workspaceWatchLease{
		client: client, workspace: "workspace",
		ref: p.MountLeaseRef{Lease: uuid.NewString()},
	}
	if err := lease.closeWithTimeout(time.Second); err != nil {
		t.Fatal(err)
	}
	if client.closeCalls != 3 {
		t.Fatalf("close attempts = %d, want 3", client.closeCalls)
	}
	if lease.ref.Lease != "" {
		t.Fatal("confirmed lease retirement must clear the local lease identity")
	}
}

func TestWorkspaceWatchLeaseCloseRetriesTransientTimeout(t *testing.T) {
	client := &fakeWorkspaceWatchClient{closed: true, closeErrors: 2}
	lease := &workspaceWatchLease{
		client: client, workspace: "workspace",
		ref: p.MountLeaseRef{Lease: uuid.NewString()},
	}
	if err := lease.closeWithTimeout(time.Second); err != nil {
		t.Fatal(err)
	}
	if client.closeCalls != 3 {
		t.Fatalf("close attempts = %d, want 3", client.closeCalls)
	}
	if lease.ref.Lease != "" {
		t.Fatal("confirmed lease retirement must clear the local lease identity")
	}
}

func TestWorkspaceWatchLeaseCloseRequiresConfirmation(t *testing.T) {
	client := &fakeWorkspaceWatchClient{closed: false}
	lease := &workspaceWatchLease{
		client: client, workspace: "workspace",
		ref: p.MountLeaseRef{Lease: uuid.NewString()},
	}
	if err := lease.closeWithTimeout(80 * time.Millisecond); err == nil {
		t.Fatal("unconfirmed lease retirement must be reported")
	}
	if lease.ref.Lease == "" {
		t.Fatal("lease identity must remain available when retirement is unconfirmed")
	}
}

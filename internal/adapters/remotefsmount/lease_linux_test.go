//go:build linux

package remotefsmount

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type reconnectMountClient struct {
	mu                sync.Mutex
	connected         bool
	generation        uint64
	currentLease      string
	nextLease         int
	nextHandle        int
	handles           map[string]uint64
	expected          p.MountMetadata
	disconnectOnRead  bool
	disconnectOnOpen  bool
	disconnectCode    string
	disconnected      bool
	readAttempts      int
	openAttempts      int
	leaseOpenAttempts int
	writeAttempts     int
	leaseRequestIDs   []string
}

func newReconnectMountClient() *reconnectMountClient {
	return &reconnectMountClient{
		connected:  true,
		generation: 1,
		handles:    make(map[string]uint64),
		expected: p.MountMetadata{
			RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file", Mode: 0600, Size: 12, ModifiedNS: 123},
			Identity:         "file-identity",
		},
	}
}

func decodeReconnectPayload(in any, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (c *reconnectMountClient) offlineError() error {
	code := c.disconnectCode
	if code == "" {
		code = p.CodeWorkspaceOffline
	}
	return p.NewProtocolError(code, "test connector temporarily offline")
}

func (c *reconnectMountClient) reconnectAfter(delay time.Duration) {
	time.Sleep(delay)
	c.mu.Lock()
	c.generation++
	c.handles = make(map[string]uint64)
	c.currentLease = ""
	c.connected = true
	c.mu.Unlock()
}

func (c *reconnectMountClient) MountRead(ctx context.Context, workspace, op string, in, out any) error {
	if workspace != "workspace" {
		return fmt.Errorf("unexpected workspace %q", workspace)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := decodeReconnectPayload(in, &fields); err != nil {
		return err
	}
	var lease p.MountLeaseRef
	_ = json.Unmarshal(fields["mountLease"], &lease.Lease)

	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.offlineError()
	}
	switch op {
	case p.OperationMountLeaseOpen:
		var request p.MountLeaseOpenRequest
		if err := decodeReconnectPayload(in, &request); err != nil {
			return err
		}
		c.leaseOpenAttempts++
		c.leaseRequestIDs = append(c.leaseRequestIDs, request.RequestID)
		if request.ConnectorID != "connector" || request.RootIdentity != "root-identity" || !request.Writable {
			return fmt.Errorf("unexpected lease scope: %#v", request)
		}
		if c.currentLease == "" {
			c.nextLease++
			c.currentLease = fmt.Sprintf("lease-%d", c.nextLease)
		}
		*out.(*p.MountLeaseResult) = p.MountLeaseResult{
			MountLeaseRef: p.MountLeaseRef{Lease: c.currentLease},
			ConnectorID:   "connector", RootIdentity: "root-identity", Writable: true,
			TTLMS: p.MountLeaseTTLMS,
		}
		return nil
	case p.OperationMountLookup:
		var request p.MountPathRequest
		if err := decodeReconnectPayload(in, &request); err != nil {
			return err
		}
		if lease.Lease != c.currentLease {
			return p.NewProtocolError(p.CodeMountLeaseExpired, "old lease expired")
		}
		if request.Path != "." || request.Identity != "root-identity" {
			return fmt.Errorf("unexpected root lookup: %#v", request)
		}
		*out.(*p.MountMetadata) = p.MountMetadata{
			RemoteFSMetadata: p.RemoteFSMetadata{Kind: "directory", Mode: 0700, Size: 0, ModifiedNS: 456},
			Identity:         "root-identity",
		}
		return nil
	case p.OperationMountOpen:
		c.openAttempts++
		if c.disconnectOnOpen {
			c.disconnectOnOpen = false
			c.connected = false
			return c.offlineError()
		}
		var request p.MountPathRequest
		if err := decodeReconnectPayload(in, &request); err != nil {
			return err
		}
		if lease.Lease != c.currentLease {
			return p.NewProtocolError(p.CodeMountLeaseExpired, "old lease expired")
		}
		if request.Path != "file.txt" || request.Identity != "file-identity" {
			return fmt.Errorf("unexpected file open: %#v", request)
		}
		c.nextHandle++
		handle := fmt.Sprintf("handle-%d", c.nextHandle)
		c.handles[handle] = c.generation
		*out.(*p.MountOpenResult) = p.MountOpenResult{Handle: handle, Metadata: c.expected}
		return nil
	case p.OperationMountRead:
		c.readAttempts++
		if c.disconnectOnRead && !c.disconnected {
			c.disconnected = true
			c.connected = false
			c.currentLease = ""
			go c.reconnectAfter(350 * time.Millisecond)
			return c.offlineError()
		}
		if lease.Lease != c.currentLease {
			return p.NewProtocolError(p.CodeMountLeaseExpired, "old lease expired")
		}
		var request p.MountReadRequest
		if err := decodeReconnectPayload(in, &request); err != nil {
			return err
		}
		if generation, ok := c.handles[request.Handle]; !ok || generation != c.generation {
			return p.NewProtocolError(p.CodeStaleHandle, "handle belongs to a retired connector session")
		}
		*out.(*p.RemoteFSReadResult) = p.RemoteFSReadResult{Data: []byte("resumed-data"), EOF: true}
		return nil
	default:
		return fmt.Errorf("unexpected read operation %q", op)
	}
}

func (c *reconnectMountClient) MountWrite(ctx context.Context, workspace, op string, in, out any) error {
	c.mu.Lock()
	c.writeAttempts++
	c.mu.Unlock()
	return c.offlineError()
}

func newReconnectLeaseClient(ctx context.Context, client *reconnectMountClient) *leasedClient {
	return &leasedClient{
		client: client, workspace: "workspace", root: "root-identity", connectorID: "connector",
		lifetime: ctx,
	}
}

func TestLeasedClientRecoversReadAndRebindsHandleAfterConnectorReconnect(t *testing.T) {
	for _, code := range []string{p.CodeWorkspaceOffline, p.CodeConnectorDisconnected, p.CodeRequestTimeout} {
		t.Run(code, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			transport := newReconnectMountClient()
			transport.disconnectOnRead = true
			transport.disconnectCode = code
			client := newReconnectLeaseClient(ctx, transport)
			volume := &volume{client: client, workspace: "workspace", rootIdentity: "root-identity", recoverHandles: true}
			handle := &handle{v: volume, id: "handle-before-reconnect", path: "file.txt", expected: transport.expected.Version()}

			result, errno := handle.Read(ctx, make([]byte, 32), 0)
			if errno != 0 || result == nil {
				t.Fatalf("read after reconnect = (%v, %v), want successful data", result, errno)
			}
			data, status := result.Bytes(make([]byte, result.Size()))
			if status != fuse.OK || string(data) != "resumed-data" {
				t.Fatalf("read bytes after reconnect = (%q, %v), want resumed-data", data, status)
			}
			if handle.id == "handle-before-reconnect" {
				t.Fatal("stale file handle was not rebound to the replacement connector session")
			}

			transport.mu.Lock()
			defer transport.mu.Unlock()
			if transport.leaseOpenAttempts < 2 {
				t.Fatalf("lease opens=%d, want initial and recovered lease", transport.leaseOpenAttempts)
			}
			if len(transport.leaseRequestIDs) < 2 || transport.leaseRequestIDs[0] == "" || transport.leaseRequestIDs[0] != transport.leaseRequestIDs[1] {
				t.Fatalf("recovery did not reuse the idempotent lease request ID: %#v", transport.leaseRequestIDs)
			}
			if transport.readAttempts < 3 {
				t.Fatalf("read attempts=%d, want disconnect, stale-handle check, and rebound read", transport.readAttempts)
			}
			if transport.openAttempts != 1 {
				t.Fatalf("file open attempts=%d, want one safe rebind", transport.openAttempts)
			}
		})
	}
}

func TestLeasedClientDoesNotReplayAmbiguousOpenOrWrite(t *testing.T) {
	t.Run("open", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		transport := newReconnectMountClient()
		transport.disconnectOnOpen = true
		client := newReconnectLeaseClient(ctx, transport)
		var opened p.MountOpenResult
		err := client.MountRead(ctx, "workspace", p.OperationMountOpen, p.MountPathRequest{Path: "file.txt", Identity: "file-identity"}, &opened)
		if p.ErrorCode(err) != p.CodeWorkspaceOffline {
			t.Fatalf("open error=%v, want workspace offline", err)
		}
		transport.mu.Lock()
		defer transport.mu.Unlock()
		if transport.openAttempts != 1 {
			t.Fatalf("ambiguous open replayed %d times", transport.openAttempts)
		}
	})

	t.Run("write", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		transport := newReconnectMountClient()
		client := newReconnectLeaseClient(ctx, transport)
		var result p.MutationResult
		err := client.MountWrite(ctx, "workspace", p.OperationMountWriteHandle, p.MountWriteHandleRequest{ID: "mutation-id", Handle: "write-handle", Operation: p.MutationWrite, Data: []byte("payload")}, &result)
		if p.ErrorCode(err) != p.CodeWorkspaceOffline {
			t.Fatalf("write error=%v, want workspace offline", err)
		}
		transport.mu.Lock()
		defer transport.mu.Unlock()
		if transport.writeAttempts != 1 {
			t.Fatalf("ambiguous write replayed %d times", transport.writeAttempts)
		}
	})
}

func TestRetryableMountReadOperationExcludesResourceAndMutationOperations(t *testing.T) {
	for _, op := range []string{
		p.OperationMountLookup, p.OperationMountList, p.OperationMountReadlink,
		p.OperationMountRead, p.OperationMountFstat, p.OperationMountReadConditional,
		p.OperationMountLookupBatch, p.OperationMountWatch,
		p.OperationMountWriteRead, p.OperationMountWriteStat,
		p.OperationMountWriteStatus, p.OperationMountMutationOutcome,
	} {
		if !retryableMountReadOperation(op) {
			t.Errorf("read-only operation %q is not retryable", op)
		}
	}
	for _, op := range []string{
		p.OperationMountOpen, p.OperationMountRelease,
		p.OperationMountWriteOpen, p.OperationMountWriteHandle, p.OperationMountWriteRelease,
		p.OperationMountMutate,
	} {
		if retryableMountReadOperation(op) {
			t.Errorf("resource/mutation operation %q is incorrectly retryable", op)
		}
	}
}

var _ fuse.ReadResult = fuse.ReadResultData(nil)

//go:build linux

package remotefsmount

import (
	"context"
	"errors"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type leaseRetirementReceiptClient struct {
	closeErr   error
	closeCalls int
}

func (c *leaseRetirementReceiptClient) MountRead(ctx context.Context, workspace, op string, _ any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if workspace != "workspace" || op != p.OperationMountLeaseClose {
		return errors.New("unexpected mount RPC")
	}
	c.closeCalls++
	if c.closeErr != nil {
		return c.closeErr
	}
	out.(*p.MountLeaseCloseResult).Closed = true
	return nil
}

func (c *leaseRetirementReceiptClient) MountWrite(context.Context, string, string, any, any) error {
	return errors.New("unexpected mount write")
}

func TestTerminalFailureDefersLeaseRetirementToManagedClose(t *testing.T) {
	closeFailure := errors.New("lease retirement receipt unavailable")
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{name: "confirmed close"},
		{name: "close error is surfaced", closeErr: closeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &leaseRetirementReceiptClient{closeErr: tc.closeErr}
			client := &leasedClient{
				client: transport, workspace: "workspace",
				lease: "acknowledged-lease", requestID: "admission-request",
			}
			client.failTerminal(p.NewProtocolError(p.CodeStaleHandle, "terminal authority mismatch"))

			if client.lease != "acknowledged-lease" {
				t.Fatalf("terminal failure discarded acknowledged lease %q", client.lease)
			}
			if transport.closeCalls != 0 {
				t.Fatalf("terminal failure retired lease before owner close: calls=%d", transport.closeCalls)
			}

			managed := &ManagedOperations{client: client, cancel: func() {}, done: make(chan struct{})}
			close(managed.done)
			err := managed.Close()
			if tc.closeErr != nil {
				if !errors.Is(err, tc.closeErr) {
					t.Fatalf("managed close error=%v, want surfaced receipt error %v", err, tc.closeErr)
				}
			} else if err != nil {
				t.Fatalf("managed close returned unexpected error: %v", err)
			}
			if transport.closeCalls != 1 {
				t.Fatalf("lease retirement calls=%d, want exactly one owner close", transport.closeCalls)
			}
			if client.lease != "" {
				t.Fatalf("owner close retained lease %q", client.lease)
			}
		})
	}
}

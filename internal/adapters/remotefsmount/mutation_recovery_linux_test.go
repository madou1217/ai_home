//go:build linux

package remotefsmount

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type lostMutationResponseClient struct {
	operationID   string
	mutationCalls int
	applied       int
	outcomeCalls  int
	outcome       p.MutationResult
}

func (c *lostMutationResponseClient) MountRead(context.Context, string, string, any, any) error {
	return errors.New("unexpected read RPC")
}

func (c *lostMutationResponseClient) MountWrite(_ context.Context, _ string, op string, in, out any) error {
	switch op {
	case p.OperationMountMutate:
		req, ok := in.(p.MutationRequest)
		if !ok {
			return errors.New("mutation request has unexpected type")
		}
		c.mutationCalls++
		c.applied++ // Authority committed the write before its response was lost.
		c.operationID = req.ID
		return p.NewProtocolError(p.CodeRequestTimeout, "injected lost response after commit")
	case p.OperationMountMutationOutcome:
		req, ok := in.(p.MountMutationOutcomeRequest)
		if !ok || req.ID != c.operationID {
			return errors.New("outcome query does not match original mutation")
		}
		c.outcomeCalls++
		*out.(*p.MutationResult) = c.outcome
		return nil
	default:
		return errors.New("unexpected write RPC: " + op)
	}
}

func TestMutationResolvesLostCommittedResponseWithoutReplay(t *testing.T) {
	id := uuid.NewString()
	transport := &lostMutationResponseClient{
		outcome: p.MutationResult{ID: id, State: "committed", Written: 7},
	}
	v := &volume{writer: transport, workspace: "workspace"}
	request := p.MutationRequest{ID: id, Operation: p.MutationWrite, Path: "file.txt", Data: []byte("payload")}

	result, errno := v.mutation(context.Background(), p.OperationMountMutate, request, id)
	if errno != 0 || result.State != "committed" || result.Written != 7 {
		t.Fatalf("mutation = (%+v, %v), want confirmed committed result", result, errno)
	}
	if transport.mutationCalls != 1 || transport.applied != 1 || transport.outcomeCalls != 1 {
		t.Fatalf("mutation calls=%d applied=%d outcome queries=%d, want 1/1/1", transport.mutationCalls, transport.applied, transport.outcomeCalls)
	}
	if v.writeBlocked {
		t.Fatal("confirmed committed outcome unexpectedly blocked the mount")
	}
}

func TestMutationKeepsWriteGateWhenLostResponseCannotBeResolved(t *testing.T) {
	for _, state := range []string{"unknown", "ambiguous"} {
		t.Run(state, func(t *testing.T) {
			id := uuid.NewString()
			transport := &lostMutationResponseClient{outcome: p.MutationResult{ID: id, State: state}}
			v := &volume{writer: transport, workspace: "workspace"}
			request := p.MutationRequest{ID: id, Operation: p.MutationWrite, Path: "file.txt", Data: []byte("payload")}

			_, errno := v.mutation(context.Background(), p.OperationMountMutate, request, id)
			wantErrno := syscall.EIO
			if state == "unknown" {
				wantErrno = syscall.ETIMEDOUT
			}
			if errno != wantErrno || !v.writeBlocked {
				t.Fatalf("unresolved mutation errno=%v blocked=%v, want %v and a closed write gate", errno, v.writeBlocked, wantErrno)
			}
			if transport.mutationCalls != 1 || transport.applied != 1 || transport.outcomeCalls != 1 {
				t.Fatalf("mutation calls=%d applied=%d outcome queries=%d, want 1/1/1", transport.mutationCalls, transport.applied, transport.outcomeCalls)
			}

			secondID := uuid.NewString()
			second := p.MutationRequest{ID: secondID, Operation: p.MutationWrite, Path: "other.txt", Data: []byte("later")}
			_, errno = v.mutation(context.Background(), p.OperationMountMutate, second, secondID)
			if errno != syscall.EIO {
				t.Fatalf("write after unresolved outcome errno=%v, want EIO", errno)
			}
			if transport.mutationCalls != 1 || transport.applied != 1 || transport.outcomeCalls != 1 {
				t.Fatalf("write gate allowed another RPC: mutation calls=%d applied=%d outcome queries=%d", transport.mutationCalls, transport.applied, transport.outcomeCalls)
			}
		})
	}
}

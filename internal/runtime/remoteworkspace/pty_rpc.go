package remoteworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"

	"github.com/madou1217/ai_home/internal/contracts/workspaceexec"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// PTYRPC belongs only to the trusted supervisor. Provider processes
// never receive this transport or management credentials.
type PTYRPC interface {
	PTY(context.Context, string, string, any, any) error
}

func (h *AuthorityPTYHost) call(ctx context.Context, op string, in, out any) error {
	_, err := h.callObserved(ctx, op, in, out)
	return err
}

// A later rejection cannot erase an earlier uncertain dispatch.
func (h *AuthorityPTYHost) callObserved(ctx context.Context, op string, in, out any) (bool, error) {
	ambiguous := false
	switch op {
	case p.OperationPTYInspectOwned, p.OperationPTYOpenOwned, p.OperationPTYCancelOwned, p.OperationPTYOpenIsolated, p.OperationPTYStatus, p.OperationPTYLeaseAcquire, p.OperationPTYLeaseStatus, p.OperationPTYLeaseRead, p.OperationPTYLeaseInput, p.OperationPTYLeaseResize, p.OperationPTYRead, p.OperationPTYInput, p.OperationPTYResize, p.OperationPTYClose:
	default:
		return false, errors.New("operation outside isolated authority PTY")
	}
	budget, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	delay := 200 * time.Millisecond
	for {
		err := h.rpc.PTY(budget, h.host.workspace, op, in, out)
		if err == nil {
			return ambiguous, nil
		}
		if budget.Err() != nil {
			return ambiguous || !definitePTYRejection(err), err
		}
		var ne net.Error
		switch p.ErrorCode(err) {
		case p.CodeWorkspaceOffline, p.CodeConnectorDisconnected, p.CodeRequestTimeout:
		default:
			if !errors.As(err, &ne) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				return ambiguous || !definitePTYRejection(err), err
			}
		}
		ambiguous = true
		select {
		case <-budget.Done():
			return ambiguous, err
		case <-time.After(delay):
		}
		delay = min(2*delay, time.Second)
	}
}
func (h *AuthorityPTYHost) openRPC(ctx context.Context, r p.RemoteExecStartRequest, size workspaceexec.PTYSize) (bool, error) {
	ref := p.PTYRef{ID: r.ID}
	req := p.PTYOpenRequest{RemoteExecStartRequest: r, Rows: size.Rows, Cols: size.Cols}
	var out p.PTYOpenResult
	op := p.OperationPTYOpenIsolated
	if r.AuthorityJournal != "" {
		op = p.OperationPTYOpenOwned
	}
	// Serialize human approval with normal command launch. A one-use
	// approval binds exact argv, size, request identity and lifetime.
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if h.host.closed {
		return false, errors.New("terminal host closed")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	uncertain, err := h.callObserved(ctx, op, req, &out)
	if p.ErrorCode(err) == p.CodeApprovalRequired {
		if uncertain {
			return true, errors.Join(p.NewProtocolError(p.CodeRemoteExecUnresolved, "prior PTY launch attempt uncertain"), err)
		}
		var list p.ListApprovalsResult
		if err = h.host.call(ctx, p.OperationListApprovals, struct{}{}, &list); err != nil {
			return false, err
		}
		raw, _ := json.Marshal(req)
		expected := "RemotePTY isolated argv: " + string(raw)
		var approval *p.ApprovalRequest
		for _, candidate := range list.Approvals {
			if candidate.Command == expected && candidate.Cwd == r.Cwd {
				if approval != nil {
					return false, errors.New("multiple matching PTY approvals")
				}
				c := candidate
				approval = &c
			}
		}
		if approval == nil {
			return false, errors.New("exact isolated PTY approval missing")
		}
		allowed, approvalErr := h.host.approve(ctx, *approval)
		if approvalErr != nil {
			return false, approvalErr
		}
		if err = h.host.call(ctx, p.OperationDecideApproval, p.DecideApprovalRequest{ID: approval.ID, Approve: allowed}, nil); err != nil {
			return false, err
		}
		if !allowed {
			return false, p.NewProtocolError(p.CodeApprovalDenied, "isolated PTY denied")
		}
		req.ApprovalID = approval.ID
		uncertain, err = h.callObserved(ctx, op, req, &out)
	}
	if err != nil {
		return uncertain || !definitePTYRejection(err), err
	}
	if out.ID != ref.ID || !out.Isolated {
		return true, errors.New("isolated PTY identity or isolation mismatch")
	}
	return true, nil
}

func definitePTYRejection(err error) bool {
	switch p.ErrorCode(err) {
	case p.CodeApprovalRequired, p.CodeApprovalDenied, p.CodeCapabilityNotAllowed, p.CodeUnsupportedOperation, p.CodeInvalidPayload, p.CodeMountLimit, p.CodePathNotFound, p.CodeNotADirectory, p.CodePathOutsideWorkspace, p.CodePermissionDenied:
		return true
	default:
		return false
	}
}

// A durable close may also fence an unadmitted launch. In both cases the
// authority must prove the exact request can never start again.
func (h *AuthorityPTYHost) cancelOwned(ctx context.Context, r p.PTYOpenRequest) error {
	r.ApprovalID = ""
	var result p.RemoteExecCancelResult
	if err := h.call(ctx, p.OperationPTYCancelOwned, r, &result); err != nil {
		return err
	}
	if result.ID != r.ID || (result.State != p.RemoteExecLaunchCancelled && result.State != p.RemoteExecTerminationConfirmed) {
		return p.NewProtocolError(p.CodeRemoteExecUnresolved, "invalid owned PTY cancellation proof")
	}
	return nil
}

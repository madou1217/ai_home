package workspaceconnectorapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// MountRead sends only the read-plane operations. The helper owns the
// management transport; credentials must not be passed to a provider process.
func (client *Client) MountRead(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsMountReadOperation(operation) {
		return errors.New("invalid read-only mount operation")
	}
	return client.mountRPC(ctx, workspaceID, operation, input, output)
}

// MountWrite is available only with explicit native enrollment and connector
// capability negotiation. This is the authenticated management transport.
func (client *Client) MountWrite(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsMountWriteOperation(operation) {
		return errors.New("invalid mount write operation")
	}
	return client.mountRPC(ctx, workspaceID, operation, input, output)
}

// Call exposes only the structured command/approval plane used by native ACP.
func (client *Client) Call(ctx context.Context, workspaceID, operation string, input any) (json.RawMessage, error) {
	switch operation {
	case p.OperationRemoteExecStart, p.OperationRemoteExecStartOwned, p.OperationRemoteExecInspect, p.OperationRemoteExecCancelOwned, p.OperationRemoteExecCancelLaunch, p.OperationListApprovals, p.OperationDecideApproval, p.OperationWatchJob, p.OperationInterruptJob:
	default:
		return nil, errors.New("operation outside native command plane")
	}
	var out json.RawMessage
	err := client.mountRPC(ctx, workspaceID, operation, input, &out)
	return out, err
}

// PTY is an explicit management-only surface. Native provider command
// clients do not inherit it through Call, and the Hub still enforces the
// enrolled/negotiated capability for every request.
func (client *Client) PTY(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsPTYOperation(operation) {
		return errors.New("invalid remote PTY operation")
	}
	return client.mountRPC(ctx, workspaceID, operation, input, output)
}

func (client *Client) mountRPC(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" {
		return errors.New("workspace ID required")
	}
	body, err := json.Marshal(map[string]any{"operation": operation, "payload": input})
	if err != nil {
		return err
	}
	var response struct {
		OK          bool            `json:"ok"`
		WorkspaceID string          `json:"workspaceId"`
		Operation   string          `json:"operation"`
		Result      json.RawMessage `json:"result"`
	}
	err = client.doJSON(ctx, http.MethodPost, p.ManagementPath+"/"+url.PathEscape(workspaceID)+"/rpc", body, &response)
	if err != nil {
		var remote RemoteError
		if errors.As(err, &remote) {
			return p.NewProtocolError(remote.Code, remote.Message)
		}
		return err
	}
	if !response.OK || response.WorkspaceID != workspaceID || response.Operation != operation {
		return errors.New("unexpected remote mount response")
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(response.Result, output)
}

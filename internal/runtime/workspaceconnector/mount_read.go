package workspaceconnector

import (
	"context"
	"encoding/json"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// MountRead provides a server-owned FUSE transport directly through the live
// workspace Hub. No management API request or credential is involved.
func (hub *Hub) MountRead(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsMountReadOperation(operation) {
		return p.NewProtocolError(p.CodeInvalidPayload, "invalid read-only mount operation")
	}
	if operation == p.OperationMountRead {
		if read, ok := output.(*p.RemoteFSReadResult); ok {
			return hub.mountReadBytes(ctx, workspaceID, operation, input, read)
		}
	}
	raw, err := hub.Call(ctx, workspaceID, operation, input)
	if err != nil {
		return err
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(raw, output)
}

// mountReadBytes avoids base64 encoding at both ends for negotiated binary
// response frames; an older connector continues to return standard JSON.
func (hub *Hub) mountReadBytes(ctx context.Context, workspace, op string, in any, out *p.RemoteFSReadResult) error {
	connection := hub.connection(workspace)
	if connection == nil || !connection.Active() {
		return p.NewProtocolError(p.CodeWorkspaceOffline, "workspace connector is offline")
	}
	msg, err := connection.callMessage(ctx, op, in, DefaultCallTimeout)
	if err != nil {
		return err
	}
	if msg.BinaryRead != nil {
		*out = *msg.BinaryRead
		return nil
	}
	return json.Unmarshal(msg.Payload, out)
}

// MountGeneration is a server-local liveness/identity check for bounded
// directory-handle metadata. It never serves a disconnected session's cache.
func (hub *Hub) MountGeneration(workspace string) (string, bool) {
	status, ok := hub.Status(workspace)
	return status.SessionID, ok && status.Online
}

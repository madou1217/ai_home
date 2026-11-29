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
	raw, err := hub.Call(ctx, workspaceID, operation, input)
	if err != nil {
		return err
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(raw, output)
}

package workspaceconnector

import (
	"context"
	"encoding/json"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// MountWrite is server-owned and capability gated. No public helper or
// production supervisor currently registers a writable mount.
func (hub *Hub) MountWrite(ctx context.Context, workspace, op string, in, out any) error {
	if workspace == "" || !p.IsMountWriteOperation(op) {
		return p.NewProtocolError(p.CodeInvalidPayload, "invalid mount write operation")
	}
	if op == p.OperationMountWriteRead {
		if read, ok := out.(*p.RemoteFSReadResult); ok {
			return hub.mountReadBytes(ctx, workspace, op, in, read)
		}
	}
	raw, err := hub.Call(ctx, workspace, op, in)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

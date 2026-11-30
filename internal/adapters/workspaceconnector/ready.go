package workspaceconnector

import (
	"context"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// The credential is already saved and local planes initialized. No
// requests are dispatched until the matching readiness ACK is read.
func (c *Connector) confirmReady(ctx context.Context) error {
	m := p.Message{Type: p.MessageReady, WorkspaceID: c.session.WorkspaceID, SessionID: c.session.SessionID}
	if err := c.send(ctx, m); err != nil {
		return p.NewProtocolError(p.CodeConnectorDisconnected, "cannot send connector readiness")
	}
	reply, err := readMessage(ctx, c.ws, clientHandshakeWait)
	if err != nil {
		return p.NewProtocolError(p.CodeConnectorDisconnected, "Hub readiness acknowledgement unavailable")
	}
	if reply.Type == p.MessageError {
		return messageError(reply)
	}
	if reply.Type != p.MessageReadyAck || reply.WorkspaceID != m.WorkspaceID || reply.SessionID != m.SessionID || reply.ID != "" || reply.Operation != "" || len(reply.Payload) != 0 || reply.Error != nil {
		return p.NewProtocolError(p.CodeProtocolError, "invalid Hub readiness acknowledgement")
	}
	return nil
}

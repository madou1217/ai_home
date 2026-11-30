package workspaceconnectorapi

import (
	"context"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// InspectAuthority uses the existing authenticated management inventory,
// which replaces enrollment grants with live negotiated capabilities.
func (c *Client) InspectAuthority(ctx context.Context, workspace string) (p.AuthorityView, error) {
	if workspace == "" {
		return p.AuthorityView{}, p.NewProtocolError(p.CodeInvalidPayload, "workspace identity required")
	}
	list, err := c.List(ctx)
	if err != nil {
		return p.AuthorityView{}, err
	}
	var result *WorkspaceView
	for i := range list.Workspaces {
		w := &list.Workspaces[i]
		if w.ID != workspace {
			continue
		}
		if result != nil {
			return p.AuthorityView{}, p.NewProtocolError(p.CodeProtocolError, "duplicate workspace identity")
		}
		result = w
	}
	if result == nil {
		return p.AuthorityView{}, p.NewProtocolError(p.CodeWorkspaceNotFound, "workspace not found")
	}
	if result.Revoked() || result.State == "revoked" {
		return p.AuthorityView{}, p.NewProtocolError(p.CodeWorkspaceRevoked, "workspace revoked")
	}
	if !result.Online || result.State != "online" || result.SessionID == "" {
		return p.AuthorityView{}, p.NewProtocolError(p.CodeWorkspaceOffline, "authority is not online")
	}
	if result.ConnectorID == "" {
		return p.AuthorityView{}, p.NewProtocolError(p.CodeProtocolError, "missing connector identity")
	}
	return p.AuthorityView{WorkspaceID: result.ID, ConnectorID: result.ConnectorID, SessionID: result.SessionID, Platform: result.Platform, Capabilities: p.IntersectCapabilities(result.Capabilities, result.Capabilities)}, nil
}

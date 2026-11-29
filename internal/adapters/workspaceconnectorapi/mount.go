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

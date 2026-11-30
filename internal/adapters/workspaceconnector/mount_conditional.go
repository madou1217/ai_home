package workspaceconnector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func (c *Connector) readConditional(ctx context.Context, raw json.RawMessage) (p.MountConditionalReadResult, error) {
	var out p.MountConditionalReadResult
	if c.mount == nil || !p.SupportsOperation(c.session.Capabilities, p.OperationMountReadConditional) {
		return out, p.NewProtocolError(p.CodeCapabilityNotAllowed, "conditional read not granted")
	}
	var req p.MountConditionalReadRequest
	if err := decodePayload(raw, &req); err != nil {
		return out, err
	}
	digest, err := hex.DecodeString(req.KnownSHA256)
	if req.Lease == "" || err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != req.KnownSHA256 || req.KnownLength < 0 || req.KnownLength > req.Length || req.KnownMetadata.Kind != "file" || req.KnownMetadata.Size < 0 {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "invalid conditional read proof")
	}
	read, _ := json.Marshal(req.MountReadRequest)
	value, err := c.mount.Execute(ctx, p.OperationMountRead, read)
	if err != nil {
		return out, remoteFSError(err)
	}
	current, ok := value.(p.RemoteFSReadResult)
	if !ok {
		return out, p.NewProtocolError(p.CodeInternal, "invalid authority read result")
	}
	sum := sha256.Sum256(current.Data)
	out = p.MountConditionalReadResult{SHA256: hex.EncodeToString(sum[:]), Length: len(current.Data), RemoteFSReadResult: current}
	if out.SHA256 == req.KnownSHA256 && out.Length == req.KnownLength && current.Metadata == req.KnownMetadata && current.EOF == req.KnownEOF {
		out.Unchanged = true
		out.Data = nil
	}
	if err = ctx.Err(); err != nil {
		return p.MountConditionalReadResult{}, remoteFSError(err)
	}
	return out, nil
}

package workspaceconnector

import (
	"context"
	"encoding/json"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Read-only batch. No filesystem snapshot is implied: each item receives
// the same path/identity/root validation and error mapping as an ordinary
// lookup. Nothing persists beyond this request.
func (c *Connector) lookupBatch(ctx context.Context, raw json.RawMessage) (p.MountLookupBatchResult, error) {
	var out p.MountLookupBatchResult
	if c.mount == nil || !p.SupportsOperation(c.session.Capabilities, p.OperationMountLookupBatch) {
		return out, p.NewProtocolError(p.CodeCapabilityNotAllowed, "lookup batch not granted")
	}
	var r p.MountLookupBatchRequest
	if len(raw) > p.MaxMountLookupBatchBytes {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "lookup batch too large")
	}
	if e := decodePayload(raw, &r); e != nil {
		return out, e
	}
	if r.Lease == "" || len(r.Items) < 1 || len(r.Items) > p.MaxMountLookupBatch {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "invalid lookup batch")
	}
	for _, item := range r.Items {
		if len(item.Path) > 4096 || len(item.Identity) > 256 || len(item.ParentIdentity) > 256 {
			return out, p.NewProtocolError(p.CodeInvalidPayload, "lookup batch item too large")
		}
	}
	out.Items = make([]p.MountLookupBatchItem, len(r.Items))
	for i, item := range r.Items {
		if e := ctx.Err(); e != nil {
			return p.MountLookupBatchResult{}, remoteFSError(e)
		}
		data, _ := json.Marshal(item)
		result, e := c.mount.Execute(ctx, p.OperationMountLookup, data)
		if e != nil {
			out.Items[i].Error = &p.Error{Code: p.ErrorCode(remoteFSError(e))}
			continue
		}
		md, ok := result.(p.MountMetadata)
		if !ok {
			return p.MountLookupBatchResult{}, p.NewProtocolError(p.CodeInternal, "invalid authority lookup metadata")
		}
		out.Items[i].Metadata = &md
	}
	if e := ctx.Err(); e != nil {
		return p.MountLookupBatchResult{}, remoteFSError(e)
	}
	return out, nil
}

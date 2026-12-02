package clipboarde2ee

import (
	"context"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

// InboxStore atomically authenticates a received envelope against current
// durable key/trust and commits its deduplication receipt and issuer cursor.
// The stored history remains encrypted and separate from legacy clipboard.
type InboxStore interface {
	ClipboardInboxProgress(context.Context, network.NodeID) (wire.InboxProgress, error)
	ImportClipboardInboxItem(context.Context, network.NodeID, uint64, int64, wire.Item) (wire.InboxReceipt, error)
	GetClipboardInboxEnvelope(context.Context, network.NodeID, string) (wire.Envelope, error)
}

// InboxPageSource must bind the response to the authenticated issuer and
// return the local trust epoch of that exact HTTP request.
type InboxPageSource interface {
	Issuer() network.NodeID
	PullWithEpoch(context.Context, int64) ([]wire.Item, uint64, error)
}
type Receiver struct {
	source InboxPageSource
	store  InboxStore
	codec  *Codec
	issuer network.NodeID
}

func NewReceiver(source InboxPageSource, store InboxStore, codec *Codec) (*Receiver, error) {
	if source == nil || store == nil || codec == nil {
		return nil, wire.ErrEnvelope
	}
	issuer := source.Issuer()
	if !network.ValidNodeID(issuer) || issuer == codec.local {
		return nil, wire.ErrEnvelope
	}
	return &Receiver{source: source, store: store, codec: codec, issuer: issuer}, nil
}

func (r *Receiver) Local() network.NodeID  { return r.codec.local }
func (r *Receiver) Issuer() network.NodeID { return r.issuer }

type ReceiveResult struct {
	Cursor     int64
	Imported   int
	Duplicates int
}

// PullOnce is explicitly invoked, not a background capture/paste operation.
// Valid items are committed individually in cursor order; a failed item
// leaves the cursor at the last successful transaction. Retry reads durable
// progress rather than caching a page. Invalid or stale-key items stop the
// page; any future skip policy must be explicit and durable.
func (r *Receiver) PullOnce(ctx context.Context) (result ReceiveResult, err error) {
	p, err := r.store.ClipboardInboxProgress(ctx, r.issuer)
	if err != nil {
		return result, &ReceiveError{Phase: ReceiveProgress, Cause: err}
	}
	result.Cursor = p.Cursor
	items, epoch, err := r.source.PullWithEpoch(ctx, p.Cursor)
	if err != nil {
		return result, &ReceiveError{Phase: ReceiveFetch, Cause: err}
	}
	if epoch != p.IssuerEpoch || r.source.Issuer() != r.issuer {
		return result, network.ErrEpoch
	}
	if len(items) > wire.MaxPageItems {
		return result, wire.ErrEnvelope
	}
	for _, item := range items {
		if item.Cursor <= result.Cursor || item.Envelope.Header.Recipient != r.codec.local || item.Envelope.Validate(time.Now()) != nil {
			return result, wire.ErrEnvelope
		}
		receipt, e := r.store.ImportClipboardInboxItem(ctx, r.issuer, epoch, result.Cursor, item)
		if e != nil {
			return result, &ReceiveError{Phase: ReceiveImport, Cause: e}
		}
		if receipt.Cursor != item.Cursor {
			return result, wire.ErrInboxCursor
		}
		result.Cursor = receipt.Cursor
		if receipt.Inserted {
			result.Imported++
		} else {
			result.Duplicates++
		}
	}
	return result, ctx.Err()
}

// Read authenticates and decrypts one locally imported envelope on demand.
// It does not paste to the OS, publish to legacy history, or bypass current
// pair-key fences. The caller owns the returned plaintext.
func (r *Receiver) Read(ctx context.Context, sender network.NodeID, id string) ([]byte, error) {
	e, err := r.store.GetClipboardInboxEnvelope(ctx, sender, id)
	if err != nil {
		return nil, err
	}
	return r.codec.Open(ctx, e)
}

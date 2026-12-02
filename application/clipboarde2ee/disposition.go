package clipboarde2ee

import (
	"context"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

type StaleInboxStore interface {
	PreviewClipboardStaleHead(context.Context, network.NodeID, uint64, int64, wire.Item) (wire.StaleInboxApproval, error)
	RetireClipboardStaleHead(context.Context, wire.StaleInboxApproval, wire.Item) error
}

func (r *Receiver) staleHead(ctx context.Context) (StaleInboxStore, wire.InboxProgress, wire.Item, error) {
	store, ok := r.store.(StaleInboxStore)
	if !ok {
		return nil, wire.InboxProgress{}, wire.Item{}, wire.ErrInboxDisposition
	}
	p, err := r.store.ClipboardInboxProgress(ctx, r.issuer)
	if err != nil {
		return nil, p, wire.Item{}, err
	}
	items, epoch, err := r.source.PullWithEpoch(ctx, p.Cursor)
	if err != nil {
		return nil, p, wire.Item{}, err
	}
	if epoch != p.IssuerEpoch || r.source.Issuer() != r.issuer {
		return nil, p, wire.Item{}, network.ErrEpoch
	}
	if len(items) == 0 || len(items) > wire.MaxPageItems || items[0].Cursor <= p.Cursor || items[0].Envelope.Header.Recipient != r.codec.local {
		return nil, p, wire.Item{}, wire.ErrInboxDisposition
	}
	return store, p, items[0], nil
}

// PreviewStaleHead is read-only and fetches the first currently returned item
// from the pinned issuer. It never moves a cursor or decrypts an old key.
func (r *Receiver) PreviewStaleHead(ctx context.Context) (wire.StaleInboxApproval, error) {
	s, p, item, err := r.staleHead(ctx)
	if err != nil {
		return wire.StaleInboxApproval{}, err
	}
	return s.PreviewClipboardStaleHead(ctx, r.issuer, p.IssuerEpoch, p.Cursor, item)
}

// RetireStaleHead requires a separate explicit local decision. Never invoke
// from an automatic poller or expose through a remote relay endpoint.
// Re-fetch the first item and compare the approval in the durable transaction.
func (r *Receiver) RetireStaleHead(ctx context.Context, approval wire.StaleInboxApproval) error {
	if approval.Issuer != r.issuer {
		return wire.ErrInboxDisposition
	}
	s, p, item, err := r.staleHead(ctx)
	if err != nil {
		return err
	}
	if p.Cursor != approval.After || p.IssuerEpoch != approval.IssuerEpoch || item.Cursor != approval.Cursor {
		return wire.ErrInboxDisposition
	}
	return s.RetireClipboardStaleHead(ctx, approval, item)
}

package clipboarde2ee

import (
	"context"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

type InboxViewStore interface {
	ListClipboardInbox(context.Context, *wire.InboxPosition) (wire.InboxPage, error)
}

func (r *Receiver) ListInbox(ctx context.Context, after *wire.InboxPosition) (wire.InboxPage, error) {
	s, ok := r.store.(InboxViewStore)
	if !ok {
		return wire.InboxPage{}, wire.ErrInboxMissing
	}
	return s.ListClipboardInbox(ctx, after)
}

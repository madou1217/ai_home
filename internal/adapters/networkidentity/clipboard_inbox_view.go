package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"time"
)

// ListClipboardInbox exposes only bounded local receipt metadata. It never
// returns ciphertext, key material, content previews or remote dispositions.
func (s *Store) ListClipboardInbox(ctx context.Context, after *wire.InboxPosition) (p wire.InboxPage, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			p = wire.InboxPage{}
		}
	}()
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return p, err
	}
	if after != nil && !after.Valid() {
		return p, wire.ErrInboxCursor
	}
	query := "SELECT sender,message_id,digest,expires_at,envelope FROM clipboard_inbox_receipts WHERE envelope IS NOT NULL AND expires_at>?"
	now := time.Now()
	args := []any{now.Unix()}
	if after != nil {
		query += " AND (sender>? OR (sender=? AND message_id>?))"
		args = append(args, after.Sender, after.Sender, after.MessageID)
	}
	query += " ORDER BY sender,message_id LIMIT ?"
	args = append(args, wire.InboxPageSize+1)
	release, err := s.acquireRead()
	if err != nil {
		return p, err
	}
	defer release()
	rows, err := s.readers.QueryContext(ctx, query, args...)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	p.Entries = make([]wire.InboxEntry, 0, wire.InboxPageSize)
	for rows.Next() {
		if len(p.Entries) == wire.InboxPageSize {
			v := p.Entries[len(p.Entries)-1].Position
			p.Next = &v
			break
		}
		var entry wire.InboxEntry
		var digest, raw []byte
		if err = rows.Scan(&entry.Position.Sender, &entry.Position.MessageID, &digest, &entry.ExpiresAt, &raw); err != nil {
			return p, err
		}
		if !entry.Position.Valid() || len(raw) == 0 || len(raw) > wire.MaxEnvelopeJSON {
			return p, wire.ErrEnvelope
		}
		d := sha256.Sum256(raw)
		var e wire.Envelope
		if !bytes.Equal(d[:], digest) || json.Unmarshal(raw, &e) != nil || e.Header.Sender != entry.Position.Sender || e.Header.ID != entry.Position.MessageID || e.Header.Recipient != local || e.Header.ExpiresAt != entry.ExpiresAt || e.Validate(now) != nil {
			return p, wire.ErrEnvelope
		}
		entry.CiphertextBytes = len(e.Ciphertext)
		p.Entries = append(p.Entries, entry)
	}
	return p, rows.Err()
}

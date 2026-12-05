package networkidentity

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

// ClipboardCapacity reads one bounded local SQLite snapshot. Peak scope
// counters expose imminent per-peer/issuer exhaustion without revealing IDs.
func (s *Store) ClipboardCapacity(ctx context.Context) (result wire.CapacitySnapshot, err error) {
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			result = wire.CapacitySnapshot{}
		}
	}()
	release, e := s.acquireRead()
	if e != nil {
		return result, e
	}
	defer release()
	// A canceled sql.Tx may be marked done before its automatic rollback
	// completes. Closing the pinned connection joins that rollback before
	// releasing the read guard and allowing Store.Close to close the image.
	conn, e := s.readers.Conn(ctx)
	if e != nil {
		return result, e
	}
	defer conn.Close()
	tx, e := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return result, e
	}
	defer tx.Rollback()
	for _, q := range []struct {
		name, query string
		limit       int64
	}{
		{"outbox.records", "SELECT count(*) FROM clipboard_outbox WHERE archived=0", outboxRows},
		{"outbox.peakIssuerRecords", "SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_outbox WHERE archived=0 GROUP BY issuer)", outboxIssuerRows},
		{"outbox.bytes", "SELECT coalesce(sum(length(envelope)),0) FROM clipboard_outbox", outboxBytes},
		{"outbox.peakIssuerBytes", "SELECT coalesce(max(n),0) FROM (SELECT sum(length(envelope)) n FROM clipboard_outbox GROUP BY issuer)", outboxIssuerBytes},
		{"inbox.records", "SELECT count(*) FROM clipboard_inbox_receipts WHERE archived=0", inboxReceiptsTotal},
		{"inbox.peakSenderRecords", "SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_inbox_receipts WHERE archived=0 GROUP BY sender)", inboxReceiptsPerSender},
		{"inbox.bytes", "SELECT coalesce(sum(length(envelope)),0) FROM clipboard_inbox_receipts", inboxBytesTotal},
		{"inbox.peakSenderBytes", "SELECT coalesce(max(n),0) FROM (SELECT sum(length(envelope)) n FROM clipboard_inbox_receipts GROUP BY sender)", inboxBytesPerSender},
		{"inbox.issuers", "SELECT count(*) FROM clipboard_inbox_cursors", inboxIssuersTotal},
		{"dispositions.records", "SELECT count(*) FROM clipboard_inbox_dispositions", inboxDispositionsTotal},
		{"dispositions.peakIssuerRecords", "SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_inbox_dispositions GROUP BY issuer)", inboxDispositionsPerIssuer},
		{"exchange.records", "SELECT count(*) FROM clipboard_exchange_history WHERE archived=0", clipboardExchangeHistoryTotal},
		{"exchange.peakPeerRecords", "SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_exchange_history WHERE archived=0 GROUP BY node_id)", clipboardExchangeHistoryPerPeer},
	} {
		m := wire.CapacityMetric{Name: q.name, Limit: q.limit}
		if e = tx.QueryRowContext(ctx, q.query).Scan(&m.Used); e != nil {
			return result, e
		}
		result.Metrics = append(result.Metrics, m)
	}
	now := time.Now().Unix()
	if e = tx.QueryRowContext(ctx, "SELECT coalesce(sum(length(envelope)),0) FROM clipboard_inbox_receipts WHERE expires_at<=?", now).Scan(&result.InboxExpiredBytes); e != nil {
		return result, e
	}
	if e = tx.QueryRowContext(ctx, "SELECT coalesce(sum(length(envelope)),0) FROM clipboard_outbox WHERE state IN ('pending','blocked') AND expires_at<=? AND lease_until<=?", now, now).Scan(&result.OutboxExpiredBytes); e != nil {
		return result, e
	}
	return result, tx.Commit()
}

// ClipboardIssuerCapacity exposes only the selected issuer's logical
// outbox and disposition limits. It is not an overall admission guarantee.
func (s *Store) ClipboardIssuerCapacity(ctx context.Context, issuer network.NodeID) (result wire.IssuerCapacitySnapshot, err error) {
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			result = wire.IssuerCapacitySnapshot{}
		}
	}()
	if !network.ValidNodeID(issuer) {
		return result, wire.ErrEnvelope
	}
	release, e := s.acquireRead()
	if e != nil {
		return result, e
	}
	defer release()
	// A canceled sql.Tx may be marked done before its automatic rollback
	// completes. Closing the pinned connection joins that rollback before
	// releasing the read guard and allowing Store.Close to close the image.
	conn, e := s.readers.Conn(ctx)
	if e != nil {
		return result, e
	}
	defer conn.Close()
	tx, e := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return result, e
	}
	defer tx.Rollback()
	for _, q := range []struct {
		name, query string
		limit       int64
	}{
		{"outbox.issuerRecords", "SELECT count(*) FROM clipboard_outbox WHERE issuer=? AND archived=0", outboxIssuerRows},
		{"outbox.issuerBytes", "SELECT coalesce(sum(length(envelope)),0) FROM clipboard_outbox WHERE issuer=?", outboxIssuerBytes},
		{"dispositions.issuerRecords", "SELECT count(*) FROM clipboard_inbox_dispositions WHERE issuer=?", inboxDispositionsPerIssuer},
	} {
		m := wire.CapacityMetric{Name: q.name, Limit: q.limit}
		if e = tx.QueryRowContext(ctx, q.query, issuer).Scan(&m.Used); e != nil {
			return result, e
		}
		result.Metrics = append(result.Metrics, m)
	}
	now := time.Now().Unix()
	if e = tx.QueryRowContext(ctx, "SELECT coalesce(sum(length(envelope)),0) FROM clipboard_outbox WHERE issuer=? AND state IN ('pending','blocked') AND expires_at<=? AND lease_until<=?", issuer, now, now).Scan(&result.OutboxExpiredBytes); e != nil {
		return result, e
	}
	return result, tx.Commit()
}

// PruneClipboardExpired is an explicit offline maintenance operation.
// It only removes expired payloads, retaining every replay/cursor/approval
// record and respecting active send leases. Both updates commit together.
func (s *Store) PruneClipboardExpired(ctx context.Context) (result wire.ExpiredPruneResult, err error) {
	defer func() {
		if err != nil {
			result = wire.ExpiredPruneResult{}
		}
	}()
	tx, e := s.db.BeginTx(ctx)
	if e != nil {
		return result, e
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	r, e := tx.ExecContext(ctx, "UPDATE clipboard_inbox_receipts SET envelope=NULL WHERE envelope IS NOT NULL AND expires_at<=?", now)
	if e != nil {
		return result, e
	}
	result.Inbox, e = r.RowsAffected()
	if e != nil {
		return result, e
	}
	r, e = tx.ExecContext(ctx, "UPDATE clipboard_outbox SET revision=revision+1,state='expired',reason='expired_unconfirmed',envelope=NULL,lease='',lease_until=0,next_attempt=0 WHERE state IN ('pending','blocked') AND expires_at<=? AND lease_until<=?", now, now)
	if e != nil {
		return result, e
	}
	result.Outbox, e = r.RowsAffected()
	if e != nil {
		return result, e
	}
	return result, tx.Commit()
}

// ListClipboardOutbox uses descending immutable local sequence order,
// bounded to one issuer. New entries appear on a fresh first page.
func (s *Store) ListClipboardOutbox(ctx context.Context, issuer network.NodeID, before string) (page wire.OutboxPage, err error) {
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			page = wire.OutboxPage{}
		}
	}()
	if !network.ValidNodeID(issuer) {
		return page, wire.ErrEnvelope
	}
	q := "SELECT seq,message_id,state,attempts,revision,cursor,next_attempt,expires_at FROM clipboard_outbox WHERE issuer=?"
	args := []any{issuer}
	if before != "" {
		n, e := strconv.ParseInt(before, 10, 64)
		if e != nil || n <= 0 || strconv.FormatInt(n, 10) != before {
			return page, wire.ErrEnvelope
		}
		q += " AND seq<?"
		args = append(args, n)
	}
	q += " ORDER BY seq DESC LIMIT ?"
	args = append(args, wire.OutboxPageSize+1)
	release, e := s.acquireRead()
	if e != nil {
		return page, e
	}
	defer release()
	rows, e := s.readers.QueryContext(ctx, q, args...)
	if e != nil {
		return page, e
	}
	defer rows.Close()
	type sequenced struct {
		seq   int64
		entry wire.OutboxEntry
	}
	merged := make([]sequenced, 0, 2*(wire.OutboxPageSize+1))
	migrated := s.receiptIndex != nil && s.receiptIndex.history.migratedOutbox
	page.Entries = make([]wire.OutboxEntry, 0, wire.OutboxPageSize)
	var last int64
	for rows.Next() {

		var v wire.OutboxEntry
		if e = rows.Scan(&last, &v.MessageID, &v.State, &v.Attempts, &v.Revision, &v.Cursor, &v.NextAttempt, &v.ExpiresAt); e != nil {
			return page, e
		}
		if last <= 0 || !wire.ValidMessageID(v.MessageID) || v.Revision <= 0 || v.Attempts < 0 || v.Attempts > wire.OutboxMaxAttempts || v.Cursor < 0 || v.ExpiresAt <= 0 {
			return page, wire.ErrEnvelope
		}
		switch v.State {
		case wire.OutboxPending, wire.OutboxAccepted, wire.OutboxBlocked, wire.OutboxExpired, wire.OutboxRetired:
		default:
			return page, wire.ErrEnvelope
		}
		if migrated {
			if _, hit, e := s.externalOutbox(ctx, issuer, v.MessageID); e != nil {
				return page, e
			} else if hit {
				return page, ErrHistoryIndex
			}
			if hit, e := s.receiptIndex.history.hasSequence(ctx, last); e != nil {
				return page, e
			} else if hit {
				return page, ErrHistoryIndex
			}
		}
		merged = append(merged, sequenced{last, v})
	}
	if e = rows.Err(); e != nil {
		return page, e
	}
	if e = rows.Close(); e != nil {
		return page, e
	}
	if migrated {
		h := &s.receiptIndex.history
		ext := h.outboxByIssuer[string(issuer)]
		start := 0
		if before != "" {
			n, _ := strconv.ParseInt(before, 10, 64)
			start = sort.Search(len(ext), func(i int) bool { return ext[i].value.seq < n })
		}
		if h.disk != nil {
			var n int64
			if before != "" {
				n, _ = strconv.ParseInt(before, 10, 64)
			}
			ext, e = h.disk.page(ctx, string(issuer), n)
			if e != nil {
				return page, e
			}
			start = 0
		}
		for _, x := range ext[start:min(len(ext), start+wire.OutboxPageSize+1)] {
			if e = verifyExternalOutboxAbsent(ctx, s.readers, issuer, x.id, x.value); e != nil {
				return page, e
			}
			v := x.value
			merged = append(merged, sequenced{v.seq, wire.OutboxEntry{MessageID: x.id, State: wire.OutboxState(v.state), Attempts: int(v.attempts), Revision: v.revision, Cursor: v.cursor, ExpiresAt: v.expiry}})
		}
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].seq > merged[j].seq })
	for i, x := range merged {
		if i == wire.OutboxPageSize {
			page.Next = strconv.FormatInt(merged[i-1].seq, 10)
			break
		}
		page.Entries = append(page.Entries, x.entry)
	}
	return page, nil
}

// ListClipboardOutboxByMessageID is the online projection. The continuation
// is the last visible random message ID, resolved only within this issuer.
// Never reveal or accept the installation-wide SQLite sequence online.
// Durable receipt rows are not deleted; their seq values are immutable.
func (s *Store) ListClipboardOutboxByMessageID(ctx context.Context, issuer network.NodeID, beforeID string) (wire.OutboxPage, error) {
	if !network.ValidNodeID(issuer) {
		return wire.OutboxPage{}, wire.ErrEnvelope
	}
	before := ""
	if beforeID != "" {
		if !wire.ValidMessageID(beforeID) {
			return wire.OutboxPage{}, wire.ErrEnvelope
		}
		var n int64
		release, e := s.acquireRead()
		if e != nil {
			return wire.OutboxPage{}, e
		}
		if v, hit, lookupErr := s.externalOutbox(ctx, issuer, beforeID); lookupErr != nil {
			e = lookupErr
		} else if hit {
			e = verifyExternalOutboxAbsent(ctx, s.readers, issuer, beforeID, v)
			n = v.seq
		} else {
			e = s.readers.QueryRowContext(ctx, "SELECT seq FROM clipboard_outbox WHERE issuer=? AND message_id=?", issuer, beforeID).Scan(&n)
			if e == nil && s.receiptIndex != nil && s.receiptIndex.history.migratedOutbox {
				if hit, lookupErr := s.receiptIndex.history.hasSequence(ctx, n); lookupErr != nil {
					e = lookupErr
				} else if hit {
					e = ErrHistoryIndex
				}
			}

		}
		release()
		if e != nil {
			return wire.OutboxPage{}, e
		}
		if n <= 0 {
			return wire.OutboxPage{}, wire.ErrEnvelope
		}
		before = strconv.FormatInt(n, 10)
	}
	p, e := s.ListClipboardOutbox(ctx, issuer, before)
	if e != nil {
		return wire.OutboxPage{}, e
	}
	if p.Next != "" {
		if len(p.Entries) != wire.OutboxPageSize {
			return wire.OutboxPage{}, wire.ErrEnvelope
		}
		p.Next = p.Entries[len(p.Entries)-1].MessageID
	}
	return p, nil
}

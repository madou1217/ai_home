package networkidentity

import (
	"context"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

// ResolveClipboardOutbox is an explicit local administrative action, never
// a remote directive. Exact blocked item + monotonic revision guard prevents a stale
// operator request changing a later attempt. Resume preserves the envelope
// and issuer epoch and rechecks current pair key. Retire records uncertainty,
// never claims the server did not receive the item.
func (s *Store) ResolveClipboardOutbox(ctx context.Context, issuer network.NodeID, id string, expectedRevision int64, resume bool) (st wire.OutboxStatus, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			st = wire.OutboxStatus{}
		}
	}()
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return st, err
	}
	if !network.ValidNodeID(issuer) || issuer == local || len(id) != 32 {
		return st, wire.ErrEnvelope
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	st.Issuer = issuer
	st.MessageID = id
	if e := rejectIndexedOutboxActive(ctx, tx, issuer, id); e != nil {
		return st, e
	}
	var epoch uint64
	var expiry, until int64
	var raw, digest []byte
	err = tx.QueryRowContext(ctx, "SELECT state,attempts,revision,issuer_epoch,expires_at,lease_until,envelope,digest FROM clipboard_outbox WHERE issuer=? AND message_id=?", issuer, id).Scan(&st.State, &st.Attempts, &st.Revision, &epoch, &expiry, &until, &raw, &digest)
	if err != nil {
		return st, err
	}
	if st.State != wire.OutboxBlocked || expectedRevision <= 0 || st.Revision != expectedRevision || until > time.Now().Unix() {
		return st, wire.ErrOutboxConflict
	}
	if resume {
		e, err := readOutboxEnvelope(raw, digest, id, expiry)
		if err != nil {
			return st, err
		}
		if err = outboxVerify(ctx, tx, local, issuer, epoch, e); err != nil {
			return st, err
		}
		st.State = wire.OutboxPending
		st.Attempts = 0
	} else {
		st.State = wire.OutboxRetired
		st.Reason = "retired_unconfirmed"
	}
	st.Revision++
	_, err = tx.ExecContext(ctx, "UPDATE clipboard_outbox SET revision=revision+1,state=?,attempts=?,reason=?,next_attempt=0,lease='',lease_until=0,envelope=CASE WHEN ? THEN envelope ELSE NULL END WHERE issuer=? AND message_id=?", st.State, st.Attempts, st.Reason, resume, issuer, id)
	if err != nil {
		return st, err
	}
	return st, tx.Commit()
}

// PruneClipboardOutboxExpired logically removes expired queued ciphertext,
// preserving durable terminal receipts. Never touch a live attempt.
func (s *Store) PruneClipboardOutboxExpired(ctx context.Context) (int64, error) {
	now := time.Now().Unix()
	r, err := s.db.ExecContext(ctx, "UPDATE clipboard_outbox SET revision=revision+1,state='expired',reason='expired_unconfirmed',envelope=NULL,lease='',lease_until=0,next_attempt=0 WHERE state IN ('pending','blocked') AND expires_at<=? AND lease_until<=?", now, now)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

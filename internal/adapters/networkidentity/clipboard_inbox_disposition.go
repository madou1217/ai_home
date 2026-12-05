package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

const inboxDispositionsPerIssuer = 4096
const inboxDispositionsTotal = 65536

// Archive only a locally confirmed journal, previously authenticated by
// readClipboardCommit or transitioned after a matching peer proof. No key
// material is copied. Old history not present at upgrade is not reconstructed.
func archiveClipboardConfirmed(ctx context.Context, tx identityTx, c network.ClipboardKeyCommit) error {
	defer clear(c.Stage.Secret[:])
	if c.State != network.ClipboardKeyCommitConfirmed || !c.Stage.PeerConfirmed {
		return ErrClipboardKeyCommitPending
	}
	k := c.Stage
	if e := rejectIndexedLiveExchange(ctx, tx, k.Peer, k.ExchangeID); e != nil {
		return e
	}
	// A confirmation must belong to a reserved, non-aborted permanent ID.
	// Do not create a confirmed-history row disconnected from its ledger.
	if err := checkClipboardExchangeHistory(ctx, tx, k.Peer, k.ExchangeID); err != nil {
		return err
	}
	if e := verifyIndexedConfirmed(ctx, tx, k.Peer, k.ExchangeID); e != nil {
		return e
	}
	_, err := tx.ExecContext(ctx, `INSERT OR ABORT INTO clipboard_confirmed_history(node_id,exchange_id,local_epoch,peer_epoch,local_generation,peer_generation,expires_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(node_id,exchange_id) DO NOTHING`, k.Peer, k.ExchangeID, k.LocalEpoch, k.PeerEpoch, k.LocalGeneration, k.PeerGeneration, k.ExpiresAt)
	if err != nil {
		return err
	}
	var le, pe, lg, pg uint64
	var expiry int64
	err = tx.QueryRowContext(ctx, "SELECT local_epoch,peer_epoch,local_generation,peer_generation,expires_at FROM clipboard_confirmed_history WHERE node_id=? AND exchange_id=?", k.Peer, k.ExchangeID).Scan(&le, &pe, &lg, &pg, &expiry)
	if err != nil {
		return err
	}
	if le != k.LocalEpoch || pe != k.PeerEpoch || lg != k.LocalGeneration || pg != k.PeerGeneration || expiry != k.ExpiresAt {
		return ErrClipboardKeyStageConflict
	}
	return nil
}

func inspectClipboardStaleHead(ctx context.Context, tx identityTx, local, issuer network.NodeID, epoch uint64, after int64, item wire.Item) (wire.StaleInboxApproval, error) {
	h := item.Envelope.Header
	if !network.ValidNodeID(issuer) || issuer == local || issuer == h.Sender || h.Recipient != local || after < 0 || item.Cursor <= after || item.Envelope.Validate(time.Now()) != nil {
		return wire.StaleInboxApproval{}, wire.ErrInboxDisposition
	}
	if err := clipboardServiceTrust(ctx, tx, issuer, epoch); err != nil {
		return wire.StaleInboxApproval{}, err
	}
	current, _, err := inboxProgress(ctx, tx, issuer)
	if err != nil {
		return wire.StaleInboxApproval{}, err
	}
	if current != after {
		return wire.StaleInboxApproval{}, wire.ErrInboxCursor
	}
	if hit, e := indexedDisposition(ctx, tx, issuer, item.Cursor); e != nil {
		return wire.StaleInboxApproval{}, e
	} else if hit {
		return wire.StaleInboxApproval{}, wire.ErrInboxDisposition
	}
	c, err := readClipboardCommit(ctx, tx, h.Sender)
	defer clear(c.Stage.Secret[:])
	if err != nil {
		return wire.StaleInboxApproval{}, err
	}
	if c.State != network.ClipboardKeyCommitConfirmed {
		return wire.StaleInboxApproval{}, ErrClipboardKeyCommitPending
	}
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return wire.StaleInboxApproval{}, err
	}
	k := c.Stage
	defer clear(k.Secret[:])
	if h.ExchangeID == k.ExchangeID || h.RecipientGeneration >= k.LocalGeneration || h.SenderGeneration >= k.PeerGeneration || h.RecipientEpoch > k.LocalEpoch || h.SenderEpoch > k.PeerEpoch {
		return wire.StaleInboxApproval{}, wire.ErrInboxDisposition
	}
	// Historical exchange metadata is locally archived, but the old envelope
	// itself cannot be authenticated without the retired key. Never classify
	// an arbitrary unknown, future, current or merely unconfirmed ID as stale.
	if err = checkClipboardExchangeHistory(ctx, tx, h.Sender, h.ExchangeID); err != nil {
		return wire.StaleInboxApproval{}, err
	}
	if e := verifyIndexedConfirmed(ctx, tx, h.Sender, h.ExchangeID); e != nil {
		return wire.StaleInboxApproval{}, e
	}
	var le, pe, lg, pg uint64
	var expiry int64
	le, pe, lg, pg, expiry, err = readConfirmedHistory(ctx, tx, h.Sender, h.ExchangeID)
	if err != nil {
		return wire.StaleInboxApproval{}, err
	}
	if le != h.RecipientEpoch || pe != h.SenderEpoch || lg != h.RecipientGeneration || pg != h.SenderGeneration || h.ExpiresAt > expiry {
		return wire.StaleInboxApproval{}, wire.ErrInboxDisposition
	}
	raw, err := json.Marshal(item.Envelope)
	if err != nil || len(raw) > wire.MaxEnvelopeJSON {
		return wire.StaleInboxApproval{}, wire.ErrInboxDisposition
	}
	return wire.StaleInboxApproval{Issuer: issuer, IssuerEpoch: epoch, After: after, Cursor: item.Cursor, Header: h, Digest: sha256.Sum256(raw), CurrentExchangeID: k.ExchangeID, CurrentLocalEpoch: k.LocalEpoch, CurrentPeerEpoch: k.PeerEpoch, CurrentLocalGeneration: k.LocalGeneration, CurrentPeerGeneration: k.PeerGeneration}, nil
}

func (s *Store) PreviewClipboardStaleHead(ctx context.Context, issuer network.NodeID, epoch uint64, after int64, item wire.Item) (a wire.StaleInboxApproval, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			a = wire.StaleInboxApproval{}
		}
	}()
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return a, err
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return a, err
	}
	defer tx.Rollback()
	a, err = inspectClipboardStaleHead(ctx, tx, local, issuer, epoch, after, item)
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
}

// RetireClipboardStaleHead is an internal local operator port. It commits
// exactly one observed issuer cursor and a separate unauthenticated
// disposition record. No normal import receipt, content, or old key is stored.
// The authenticated source must supply the freshly observed first item.
func (s *Store) RetireClipboardStaleHead(ctx context.Context, approval wire.StaleInboxApproval, item wire.Item) error {
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := inspectClipboardStaleHead(ctx, tx, local, approval.Issuer, approval.IssuerEpoch, approval.After, item)
	if err != nil {
		return err
	}
	if a != approval {
		return wire.ErrInboxDisposition
	}
	var n int
	if a.After == 0 {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_cursors").Scan(&n); err != nil {
			return err
		}
		if n >= inboxIssuersTotal {
			return wire.ErrInboxCapacity
		}
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_dispositions WHERE issuer=?", a.Issuer).Scan(&n); err != nil {
		return err
	}
	if n >= inboxDispositionsPerIssuer {
		return wire.ErrInboxCapacity
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_dispositions").Scan(&n); err != nil {
		return err
	}
	if n >= inboxDispositionsTotal {
		return wire.ErrInboxCapacity
	}
	if hit, e := indexedDisposition(ctx, tx, a.Issuer, a.Cursor); e != nil {
		return e
	} else if hit {
		return wire.ErrInboxDisposition
	}
	// Preserve the historical primary-key fence across the archive boundary.
	// A normally monotonic cursor already excludes an archived position.
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_disposition_archive WHERE issuer=? AND cursor=?", a.Issuer, a.Cursor).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return wire.ErrInboxDisposition
	}
	// The exact preview is retained as metadata, not a sender-authentication
	// receipt. It cannot poison global (sender,message_id) deduplication.
	audit, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT OR ABORT INTO clipboard_inbox_dispositions(issuer,cursor,digest,approval,retired_at) VALUES(?,?,?,?,?)", a.Issuer, a.Cursor, a.Digest[:], audit, time.Now().Unix())
	if err != nil {
		return err
	}
	if a.Header.ExpiresAt <= time.Now().Unix() {
		return wire.ErrInboxDisposition
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_inbox_cursors(issuer,cursor,digest) VALUES(?,?,?) ON CONFLICT(issuer) DO UPDATE SET cursor=excluded.cursor,digest=excluded.digest`, a.Issuer, a.Cursor, a.Digest[:])
	if err != nil {
		return err
	}
	return tx.Commit()
}

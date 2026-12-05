package networkidentity

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	codec "github.com/madou1217/ai_home/application/clipboarde2ee"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

const inboxReceiptsPerSender = 4096
const inboxReceiptsTotal = 65536
const inboxIssuersTotal = 256
const inboxBytesPerSender = 16 << 20
const inboxBytesTotal = 64 << 20

func (s *Store) clipboardInboxLocal(ctx context.Context) (network.NodeID, error) {
	k, err := s.Identity(ctx)
	if err != nil {
		return "", err
	}
	defer clear(k)
	if len(k) != ed25519.PrivateKeySize {
		return "", network.ErrIdentity
	}
	return network.DeriveNodeID(k.Public().(ed25519.PublicKey))
}
func inboxProgress(ctx context.Context, tx identityTx, issuer network.NodeID) (cursor int64, digest []byte, err error) {
	err = tx.QueryRowContext(ctx, "SELECT cursor,digest FROM clipboard_inbox_cursors WHERE issuer=?", issuer).Scan(&cursor, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err == nil && (cursor <= 0 || len(digest) != 32) {
		return 0, nil, wire.ErrInboxCursor
	}
	return
}

func (s *Store) ClipboardInboxProgress(ctx context.Context, issuer network.NodeID) (p wire.InboxProgress, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			p = wire.InboxProgress{}
		}
	}()
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return p, err
	}
	if !network.ValidNodeID(issuer) || issuer == local {
		return p, network.ErrIdentity
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	r, err := queryTrust(ctx, tx, issuer)
	if err != nil {
		return p, err
	}
	if err = clipboardServiceTrust(ctx, tx, issuer, r.Epoch); err != nil {
		return p, err
	}
	p.IssuerEpoch = r.Epoch
	p.Cursor, _, err = inboxProgress(ctx, tx, issuer)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

// ImportClipboardInboxItem is an internal device-only port. The issuer and
// epoch are from the authenticated page source, not the envelope. All
// durable key checks, AEAD authentication, receipt, ciphertext and cursor
// updates run under one identity-db immediate writer transaction. No
// plaintext or device private key is persisted in the inbox.
func (s *Store) ImportClipboardInboxItem(ctx context.Context, issuer network.NodeID, epoch uint64, expected int64, item wire.Item) (receipt wire.InboxReceipt, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			receipt = wire.InboxReceipt{}
		}
	}()
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return receipt, err
	}
	h := item.Envelope.Header
	if !network.ValidNodeID(issuer) || issuer == local || issuer == h.Sender || h.Recipient != local || expected < 0 || item.Cursor <= expected || item.Envelope.Validate(time.Now()) != nil {
		return receipt, wire.ErrEnvelope
	}
	raw, err := json.Marshal(item.Envelope)
	if err != nil || len(raw) > wire.MaxEnvelopeJSON {
		return receipt, wire.ErrEnvelope
	}
	digest := sha256.Sum256(raw)
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return receipt, err
	}
	defer tx.Rollback()
	if err = clipboardServiceTrust(ctx, tx, issuer, epoch); err != nil {
		return receipt, err
	}
	current, lastDigest, err := inboxProgress(ctx, tx, issuer)
	if err != nil {
		return receipt, err
	}
	if current != expected && current != item.Cursor {
		return receipt, wire.ErrInboxCursor
	}
	c, err := readClipboardCommit(ctx, tx, h.Sender)
	defer clear(c.Stage.Secret[:])
	if err != nil {
		return receipt, err
	}
	if c.State != network.ClipboardKeyCommitConfirmed {
		return receipt, ErrClipboardKeyCommitPending
	}
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return receipt, err
	}
	if err = codec.VerifyInboxEnvelope(ctx, local, c.Stage, item.Envelope); err != nil {
		return receipt, err
	}
	if hit, e := indexedDisposition(ctx, tx, issuer, item.Cursor); e != nil {
		return receipt, e
	} else if hit {
		return receipt, wire.ErrInboxDisposition
	}
	// Confirmed plaintext has been immediately cleared by the pure verifier.
	// Only authenticated ciphertext and its digest enter the transaction.
	prior, exists, err := s.receiptIndex.prior(ctx, tx, h.Sender, h.ID)
	if err != nil {
		return receipt, err
	}
	if exists && !bytes.Equal(prior, digest[:]) {
		return receipt, wire.ErrInboxReplay
	}
	if current == item.Cursor {
		if !exists || !bytes.Equal(lastDigest, digest[:]) {
			return receipt, wire.ErrInboxCursor
		}
		receipt.Cursor = current
		return receipt, tx.Commit()
	}
	if current == 0 {
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_inbox_cursors").Scan(&n); err != nil {
			return receipt, err
		}
		if n >= inboxIssuersTotal {
			return receipt, wire.ErrInboxCapacity
		}
	}
	if !exists {
		if _, err = tx.ExecContext(ctx, "UPDATE clipboard_inbox_receipts SET envelope=NULL WHERE envelope IS NOT NULL AND expires_at<=?", time.Now().Unix()); err != nil {
			return receipt, err
		}
		var n, total int64
		for _, q := range []struct {
			sql          string
			args         []any
			count, bytes int64
		}{
			{"SELECT coalesce(sum(CASE WHEN archived=0 THEN 1 ELSE 0 END),0),coalesce(sum(length(envelope)),0) FROM clipboard_inbox_receipts WHERE sender=?", []any{h.Sender}, inboxReceiptsPerSender, inboxBytesPerSender},
			{"SELECT coalesce(sum(CASE WHEN archived=0 THEN 1 ELSE 0 END),0),coalesce(sum(length(envelope)),0) FROM clipboard_inbox_receipts", nil, inboxReceiptsTotal, inboxBytesTotal},
		} {
			if err = tx.QueryRowContext(ctx, q.sql, q.args...).Scan(&n, &total); err != nil {
				return receipt, err
			}
			if n >= q.count || total > q.bytes-int64(len(raw)) {
				return receipt, wire.ErrInboxCapacity
			}
		}
		_, err = tx.ExecContext(ctx, "INSERT OR ABORT INTO clipboard_inbox_receipts(sender,message_id,digest,expires_at,envelope) VALUES(?,?,?,?,?)", h.Sender, h.ID, digest[:], h.ExpiresAt, raw)
		if err != nil {
			return receipt, err
		}
	}
	if h.ExpiresAt <= time.Now().Unix() || c.Stage.ExpiresAt <= time.Now().Unix() {
		return receipt, wire.ErrEnvelope
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_inbox_cursors(issuer,cursor,digest) VALUES(?,?,?) ON CONFLICT(issuer) DO UPDATE SET cursor=excluded.cursor,digest=excluded.digest`, issuer, item.Cursor, digest[:])
	if err != nil {
		return receipt, err
	}
	if err = tx.Commit(); err != nil {
		return receipt, err
	}
	return wire.InboxReceipt{Cursor: item.Cursor, Inserted: !exists}, nil
}

// GetClipboardInboxEnvelope only returns a live, integrity-matched
// ciphertext. Plaintext access must still go through the strict device codec.
func (s *Store) GetClipboardInboxEnvelope(ctx context.Context, sender network.NodeID, id string) (result wire.Envelope, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			result = wire.Envelope{}
		}
	}()
	if !network.ValidNodeID(sender) || len(id) != 32 {
		return result, wire.ErrEnvelope
	}
	var raw, digest []byte
	var expiry int64
	release, err := s.acquireRead()
	if err != nil {
		return result, err
	}
	defer release()
	err = s.readers.QueryRowContext(ctx, "SELECT envelope,digest,expires_at FROM clipboard_inbox_receipts WHERE sender=? AND message_id=? AND envelope IS NOT NULL AND expires_at>?", sender, id, time.Now().Unix()).Scan(&raw, &digest, &expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return result, wire.ErrInboxMissing
	}
	if err != nil {
		return result, err
	}
	if len(raw) == 0 || len(raw) > wire.MaxEnvelopeJSON {
		return result, wire.ErrEnvelope
	}
	check := sha256.Sum256(raw)
	if !bytes.Equal(check[:], digest) || json.Unmarshal(raw, &result) != nil || result.Header.Sender != sender || result.Header.ID != id || result.Header.ExpiresAt != expiry || result.Validate(time.Now()) != nil {
		return result, wire.ErrEnvelope
	}
	return result, nil
}

// PruneClipboardInboxExpired drops only expired ciphertext, never the
// replay receipts or high-water cursors. This is logical deletion, not
// physical erase or backup rollback protection.
func (s *Store) PruneClipboardInboxExpired(ctx context.Context) (int64, error) {
	r, err := s.db.ExecContext(ctx, "UPDATE clipboard_inbox_receipts SET envelope=NULL WHERE envelope IS NOT NULL AND expires_at<=?", time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

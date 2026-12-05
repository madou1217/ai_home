package networkidentity

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	codec "github.com/madou1217/ai_home/application/clipboarde2ee"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"time"
)

const outboxRows = 65536
const outboxIssuerRows = 4096
const outboxBytes = 64 << 20
const outboxIssuerBytes = 16 << 20

func outboxVerify(ctx context.Context, tx identityTx, local, issuer network.NodeID, epoch uint64, e wire.Envelope) error {
	if e.Header.Sender != local || e.Header.Recipient == issuer || issuer == local || !network.ValidNodeID(issuer) {
		return network.ErrIdentity
	}
	if err := clipboardServiceTrust(ctx, tx, issuer, epoch); err != nil {
		return err
	}
	c, err := readClipboardCommit(ctx, tx, e.Header.Recipient)
	defer clear(c.Stage.Secret[:])
	if err != nil {
		return err
	}
	if c.State != network.ClipboardKeyCommitConfirmed {
		return ErrClipboardKeyCommitPending
	}
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return err
	}
	return codec.VerifyOutboxEnvelope(ctx, local, c.Stage, e)
}

// EnqueueClipboardOutbox retains only an authenticated envelope. Binding to
// the current local issuer epoch prohibits automatic rerouting or regrant.
func (s *Store) EnqueueClipboardOutbox(ctx context.Context, issuer network.NodeID, e wire.Envelope) (st wire.OutboxStatus, err error) {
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
	if err = e.Validate(time.Now()); err != nil {
		return st, err
	}
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > wire.MaxEnvelopeJSON {
		return st, wire.ErrEnvelope
	}
	digest := sha256.Sum256(raw)
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	r, err := queryTrust(ctx, tx, issuer)
	if err != nil {
		return st, err
	}
	if err = outboxVerify(ctx, tx, local, issuer, r.Epoch, e); err != nil {
		return st, err
	}
	st.Issuer = issuer
	st.MessageID = e.Header.ID
	if err = verifyIndexedOutbox(ctx, tx, issuer, st.MessageID); err != nil {
		return st, err
	}
	if v, hit, e := s.externalOutbox(ctx, issuer, st.MessageID); e != nil {
		return st, e
	} else if hit {
		if v.digest != digest || uint64(v.epoch) != r.Epoch {
			return st, wire.ErrOutboxConflict
		}
		return externalOutboxStatus(issuer, st.MessageID, v), tx.Commit()
	}
	var old []byte
	var epoch uint64
	err = tx.QueryRowContext(ctx, "SELECT state,attempts,revision,next_attempt,cursor,reason,digest,issuer_epoch FROM clipboard_outbox WHERE issuer=? AND message_id=?", issuer, st.MessageID).Scan(&st.State, &st.Attempts, &st.Revision, &st.NextAttempt, &st.Cursor, &st.Reason, &old, &epoch)
	if err == nil {
		if h := historyForTx(tx); h != nil && h.migratedOutbox {
			if err = rejectIndexedOutboxActive(ctx, tx, issuer, st.MessageID); err != nil {
				return st, err
			}
		}
		if !bytes.Equal(old, digest[:]) || epoch != r.Epoch {
			return st, wire.ErrOutboxConflict
		}
		return st, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return st, err
	}
	for _, q := range []struct {
		query        string
		args         []any
		count, limit int64
	}{
		{"SELECT coalesce(sum(CASE WHEN archived=0 THEN 1 ELSE 0 END),0),coalesce(sum(length(envelope)),0) FROM clipboard_outbox WHERE issuer=?", []any{issuer}, outboxIssuerRows, outboxIssuerBytes},
		{"SELECT coalesce(sum(CASE WHEN archived=0 THEN 1 ELSE 0 END),0),coalesce(sum(length(envelope)),0) FROM clipboard_outbox", nil, outboxRows, outboxBytes},
	} {
		var n, b int64
		if err = tx.QueryRowContext(ctx, q.query, q.args...).Scan(&n, &b); err != nil {
			return st, err
		}
		if n >= q.count || b > q.limit-int64(len(raw)) {
			return st, wire.ErrOutboxCapacity
		}
	}
	floor, e2 := outboxAllocationFloor(ctx, tx)
	if e2 != nil {
		return st, e2
	}
	st.State = wire.OutboxPending
	st.Revision = 1
	_, err = tx.ExecContext(ctx, "INSERT OR ABORT INTO clipboard_outbox(issuer,message_id,issuer_epoch,expires_at,digest,envelope,state) VALUES(?,?,?,?,?,?,?)", issuer, st.MessageID, r.Epoch, e.Header.ExpiresAt, digest[:], raw, st.State)
	if err != nil {
		return st, err
	}
	if err = verifyOutboxAllocation(ctx, tx, issuer, st.MessageID, floor); err != nil {
		return st, err
	}
	return st, tx.Commit()
}

func readOutboxEnvelope(raw, digest []byte, id string, expiry int64) (e wire.Envelope, err error) {
	if len(raw) == 0 || len(raw) > wire.MaxEnvelopeJSON {
		return e, wire.ErrEnvelope
	}
	d := sha256.Sum256(raw)
	if !bytes.Equal(digest, d[:]) || json.Unmarshal(raw, &e) != nil || e.Header.ID != id || e.Header.ExpiresAt != expiry {
		return wire.Envelope{}, wire.ErrEnvelope
	}
	return e, nil
}

// ClaimClipboardOutbox selects the first unresolved item for the issuer.
// Blocked heads stop the queue; expired items get an explicit terminal state.
// Attempts and lease are committed before any network request.
func (s *Store) ClaimClipboardOutbox(ctx context.Context, issuer network.NodeID) (claim wire.OutboxClaim, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			claim = wire.OutboxClaim{}
		}
	}()
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return claim, err
	}
	if !network.ValidNodeID(issuer) || issuer == local {
		return claim, network.ErrIdentity
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return claim, err
	}
	defer tx.Rollback()
	st := &claim.Status
	st.Issuer = issuer
	var raw, digest []byte
	var expiry int64
	err = tx.QueryRowContext(ctx, "SELECT message_id,issuer_epoch,expires_at,digest,envelope,state,attempts,revision,next_attempt,cursor,reason,lease,lease_until FROM clipboard_outbox WHERE issuer=? AND state IN ('pending','blocked') ORDER BY seq LIMIT 1", issuer).Scan(&st.MessageID, &claim.IssuerEpoch, &expiry, &digest, &raw, &st.State, &st.Attempts, &st.Revision, &st.NextAttempt, &st.Cursor, &st.Reason, &claim.Lease, &claim.LeaseUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return wire.OutboxClaim{}, tx.Commit()
	}
	if err == nil {
		if e := rejectIndexedOutboxActive(ctx, tx, issuer, st.MessageID); e != nil {
			return claim, e
		}
	}
	if err != nil {
		return claim, err
	}
	now := time.Now().Unix()
	// Never return a live claim to another worker.
	if claim.LeaseUntil > now {
		st.NextAttempt = claim.LeaseUntil
		claim.Lease = ""
		claim.LeaseUntil = 0
		return claim, tx.Commit()
	}
	claim.Lease = ""
	claim.LeaseUntil = 0
	terminal := func(state wire.OutboxState, reason string, drop bool) error {
		st.State = state
		st.Reason = reason
		st.NextAttempt = 0
		st.Revision++
		_, e := tx.ExecContext(ctx, "UPDATE clipboard_outbox SET revision=revision+1,state=?,reason=?,next_attempt=0,lease='',lease_until=0,envelope=CASE WHEN ? THEN NULL ELSE envelope END WHERE issuer=? AND message_id=?", state, reason, drop, issuer, st.MessageID)
		if e != nil {
			return e
		}
		return tx.Commit()
	}
	if expiry <= now {
		return claim, terminal(wire.OutboxExpired, "expired_unconfirmed", true)
	}
	if st.State == wire.OutboxBlocked {
		return claim, tx.Commit()
	}
	if st.Attempts >= wire.OutboxMaxAttempts {
		return claim, terminal(wire.OutboxBlocked, "retry_exhausted", false)
	}
	if st.NextAttempt > now {
		return claim, tx.Commit()
	}
	e, err := readOutboxEnvelope(raw, digest, st.MessageID, expiry)
	if err != nil {
		return claim, terminal(wire.OutboxBlocked, "data_blocked", false)
	}
	if err = outboxVerify(ctx, tx, local, issuer, claim.IssuerEpoch, e); err != nil {
		return claim, terminal(wire.OutboxBlocked, "authorization_or_key_blocked", false)
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return claim, err
	}
	claim.Lease = hex.EncodeToString(nonce[:])
	claim.LeaseUntil = now + int64(wire.OutboxLeaseDuration/time.Second)
	st.Attempts++
	st.Revision++
	st.Reason = ""
	st.NextAttempt = 0
	_, err = tx.ExecContext(ctx, "UPDATE clipboard_outbox SET revision=revision+1,attempts=?,next_attempt=0,reason='',lease=?,lease_until=? WHERE issuer=? AND message_id=?", st.Attempts, claim.Lease, claim.LeaseUntil, issuer, st.MessageID)
	if err != nil {
		return claim, err
	}
	if err = tx.Commit(); err != nil {
		return claim, err
	}
	claim.Envelope = e
	return claim, nil
}

// Recheck exact lease, bytes and current pair/issuer trust before network
// transmission. No DB transaction is held across network I/O.
func (s *Store) CheckClipboardOutboxClaim(ctx context.Context, c wire.OutboxClaim) error {
	local, err := s.clipboardInboxLocal(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if e := rejectIndexedOutboxActive(ctx, tx, c.Status.Issuer, c.Status.MessageID); e != nil {
		return e
	}
	var lease string
	var until, revision int64
	var epoch uint64
	var digest []byte
	err = tx.QueryRowContext(ctx, "SELECT lease,lease_until,issuer_epoch,digest,revision FROM clipboard_outbox WHERE issuer=? AND message_id=? AND state='pending'", c.Status.Issuer, c.Status.MessageID).Scan(&lease, &until, &epoch, &digest, &revision)
	if err != nil {
		return err
	}
	if lease == "" || lease != c.Lease || until != c.LeaseUntil || until <= time.Now().Unix() || epoch != c.IssuerEpoch || revision != c.Status.Revision {
		return wire.ErrOutboxLease
	}
	raw, err := json.Marshal(c.Envelope)
	if err != nil {
		return err
	}
	d := sha256.Sum256(raw)
	if !bytes.Equal(digest, d[:]) || c.Envelope.Header.ID != c.Status.MessageID {
		return wire.ErrOutboxConflict
	}
	if err = outboxVerify(ctx, tx, local, c.Status.Issuer, epoch, c.Envelope); err != nil {
		return err
	}
	return tx.Commit()
}

// Finish records an authenticated issuer receipt or persists a retry/block.
// The lease CAS prevents late responses overwriting a later attempt.
// Accepted means server storage, not recipient delivery.
func (s *Store) FinishClipboardOutbox(ctx context.Context, c wire.OutboxClaim, outcome wire.OutboxOutcome, cursor int64) (st wire.OutboxStatus, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			st = wire.OutboxStatus{}
		}
	}()
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	st.Issuer = c.Status.Issuer
	st.MessageID = c.Status.MessageID
	if e := rejectIndexedOutboxActive(ctx, tx, c.Status.Issuer, c.Status.MessageID); e != nil {
		return st, e
	}
	var lease string
	var until int64
	var epoch uint64
	var digest []byte
	err = tx.QueryRowContext(ctx, "SELECT attempts,revision,lease,lease_until,issuer_epoch,digest FROM clipboard_outbox WHERE issuer=? AND message_id=? AND state='pending'", st.Issuer, st.MessageID).Scan(&st.Attempts, &st.Revision, &lease, &until, &epoch, &digest)
	if err != nil {
		return st, err
	}
	if lease == "" || lease != c.Lease || until != c.LeaseUntil || until <= time.Now().Unix() || epoch != c.IssuerEpoch || st.Attempts != c.Status.Attempts || st.Revision != c.Status.Revision {
		return st, wire.ErrOutboxLease
	}
	raw, e := json.Marshal(c.Envelope)
	if e != nil {
		return st, e
	}
	d := sha256.Sum256(raw)
	if !bytes.Equal(digest, d[:]) || c.Envelope.Header.ID != st.MessageID {
		return st, wire.ErrOutboxConflict
	}
	switch outcome {
	case wire.OutboxSuccess:
		if cursor <= 0 {
			return st, wire.ErrEnvelope
		}
		st.State = wire.OutboxAccepted
		st.Cursor = cursor
	case wire.OutboxRetry:
		if cursor != 0 {
			return st, wire.ErrEnvelope
		}
		if st.Attempts >= wire.OutboxMaxAttempts {
			st.State = wire.OutboxBlocked
			st.Reason = "retry_exhausted"
		} else {
			st.State = wire.OutboxPending
			st.Reason = "retry_pending"
			delay := int64(2) << uint(st.Attempts-1)
			if delay > 120 {
				delay = 120
			}
			st.NextAttempt = time.Now().Unix() + delay + 1
		}
	case wire.OutboxReject:
		if cursor != 0 {
			return st, wire.ErrEnvelope
		}
		st.State = wire.OutboxBlocked
		st.Reason = "send_blocked"
	default:
		return st, wire.ErrEnvelope
	}
	st.Revision++
	_, err = tx.ExecContext(ctx, "UPDATE clipboard_outbox SET revision=revision+1,state=?,reason=?,next_attempt=?,cursor=?,lease='',lease_until=0,envelope=CASE WHEN ? THEN NULL ELSE envelope END WHERE issuer=? AND message_id=?", st.State, st.Reason, st.NextAttempt, st.Cursor, st.State == wire.OutboxAccepted, st.Issuer, st.MessageID)
	if err != nil {
		return st, err
	}
	return st, tx.Commit()
}
func (s *Store) ClipboardOutboxStatus(ctx context.Context, issuer network.NodeID, id string) (st wire.OutboxStatus, err error) {
	st.Issuer = issuer
	st.MessageID = id
	release, err := s.acquireRead()
	if err != nil {
		return wire.OutboxStatus{}, err
	}
	defer release()
	if v, hit, e := s.externalOutbox(ctx, issuer, id); e != nil {
		return wire.OutboxStatus{}, e
	} else if hit {
		if e := verifyExternalOutboxAbsent(ctx, s.readers, issuer, id, v); e != nil {
			return wire.OutboxStatus{}, e
		}
		return externalOutboxStatus(issuer, id, v), ctx.Err()
	}
	var seq int64
	err = s.readers.QueryRowContext(ctx, "SELECT seq,state,attempts,revision,next_attempt,cursor,reason FROM clipboard_outbox WHERE issuer=? AND message_id=?", issuer, id).Scan(&seq, &st.State, &st.Attempts, &st.Revision, &st.NextAttempt, &st.Cursor, &st.Reason)
	if err == nil && s.receiptIndex != nil && s.receiptIndex.history.migratedOutbox {
		if hit, e := s.receiptIndex.history.hasSequence(ctx, seq); e != nil {
			return wire.OutboxStatus{}, e
		} else if hit || seq <= 0 {
			return wire.OutboxStatus{}, ErrHistoryIndex
		}
	}
	if err != nil {
		return wire.OutboxStatus{}, err
	}
	return st, nil
}

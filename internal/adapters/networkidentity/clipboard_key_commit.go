package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

var ErrClipboardKeyCommitPending = errors.New("clipboard_key_commit_pending")

const clipboardCommitEnvelope = "AIH-CLIPBOARD-KEY-COMMIT-1\x00"

func validClipboardCommit(c network.ClipboardKeyCommit) bool {
	return validClipboardStage(c.Stage) && c.Stage.PeerConfirmed &&
		c.State >= network.ClipboardKeyPrepared && c.State <= network.ClipboardKeyCommitConfirmed
}

func clipboardCommitBinding(c network.ClipboardKeyCommit) [32]byte {
	b := clipboardStageBinding(c.Stage)
	return sha256.Sum256([]byte(fmt.Sprintf("aih-clipboard-key-commit/1\x00%x\x00%d", b, c.State)))
}

func sealClipboardCommit(c network.ClipboardKeyCommit) ([]byte, error) {
	var raw [64]byte
	defer clear(raw[:])
	copy(raw[:32], c.Stage.Secret[:])
	b := clipboardCommitBinding(c)
	copy(raw[32:], b[:])
	sealed, err := protectKey(raw[:])
	if err != nil {
		return nil, err
	}
	return append([]byte(clipboardCommitEnvelope), sealed...), nil
}

func readClipboardCommit(ctx context.Context, tx identityTx, peer network.NodeID) (c network.ClipboardKeyCommit, err error) {
	defer func() {
		if err != nil {
			clear(c.Stage.Secret[:])
			c = network.ClipboardKeyCommit{}
		}
	}()
	k := &c.Stage
	k.Peer = peer
	k.PeerConfirmed = true
	var sealed []byte
	err = tx.QueryRowContext(ctx, `SELECT local_epoch,peer_epoch,local_generation,peer_generation,exchange_id,expires_at,state,sealed_key FROM clipboard_key_commits WHERE node_id=?`, peer).Scan(&k.LocalEpoch, &k.PeerEpoch, &k.LocalGeneration, &k.PeerGeneration, &k.ExchangeID, &k.ExpiresAt, &c.State, &sealed)
	if err != nil {
		return c, err
	}
	defer clear(sealed)
	if !validClipboardCommit(c) || !bytes.HasPrefix(sealed, []byte(clipboardCommitEnvelope)) || len(sealed) > 65536+len(clipboardCommitEnvelope) {
		return c, ErrClipboardPeerKeyInvalid
	}
	if err = rejectIndexedLiveExchange(ctx, tx, peer, k.ExchangeID); err != nil {
		return c, err
	}
	if err = checkClipboardExchangeHistory(ctx, tx, peer, k.ExchangeID); err != nil {
		return c, err
	}
	raw, e := unprotectKey(bytes.Clone(sealed[len(clipboardCommitEnvelope):]))
	if e != nil {
		return c, ErrClipboardPeerKeyInvalid
	}
	defer clear(raw)
	b := clipboardCommitBinding(c)
	if len(raw) != 64 || subtle.ConstantTimeCompare(raw[32:], b[:]) != 1 {
		return c, ErrClipboardPeerKeyInvalid
	}
	copy(k.Secret[:], raw[:32])
	if k.Secret == [32]byte{} {
		return c, ErrClipboardPeerKeyInvalid
	}
	return c, nil
}

func writeClipboardCommit(ctx context.Context, tx identityTx, c network.ClipboardKeyCommit) error {
	sealed, err := sealClipboardCommit(c)
	if err != nil {
		return err
	}
	defer clear(sealed)
	k := c.Stage
	defer clear(k.Secret[:])
	if err = ctx.Err(); err != nil {
		return err
	}
	if k.ExpiresAt <= time.Now().Unix() {
		return ErrClipboardPeerKeyExpired
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_key_commits(node_id,local_epoch,peer_epoch,local_generation,peer_generation,exchange_id,expires_at,state,sealed_key)
VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET local_epoch=excluded.local_epoch,peer_epoch=excluded.peer_epoch,local_generation=excluded.local_generation,peer_generation=excluded.peer_generation,exchange_id=excluded.exchange_id,expires_at=excluded.expires_at,state=excluded.state,sealed_key=excluded.sealed_key`, k.Peer, k.LocalEpoch, k.PeerEpoch, k.LocalGeneration, k.PeerGeneration, k.ExchangeID, k.ExpiresAt, c.State, sealed)
	return err
}

func clipboardCommitActive(k network.ClipboardKeyStage) ClipboardPeerKey {
	defer clear(k.Secret[:])
	return ClipboardPeerKey{Peer: k.Peer, Generation: k.LocalGeneration, TrustEpoch: k.LocalEpoch, ExchangeID: k.ExchangeID, ExpiresAt: k.ExpiresAt, Secret: k.Secret}
}
func sameClipboardActive(a, b ClipboardPeerKey) bool {
	match := subtle.ConstantTimeCompare(a.Secret[:], b.Secret[:]) == 1
	clear(a.Secret[:])
	clear(b.Secret[:])
	return match && a == b
}

func checkClipboardCommit(ctx context.Context, tx identityTx, c network.ClipboardKeyCommit) error {
	k := c.Stage
	defer clear(k.Secret[:])
	if err := clipboardKeyTrust(ctx, tx, k.Peer, k.LocalEpoch); err != nil {
		return err
	}
	if k.ExpiresAt <= time.Now().Unix() {
		return ErrClipboardPeerKeyExpired
	}
	if c.State == network.ClipboardKeyPrepared {
		if err := currentClipboardStageCAS(ctx, tx, k); err != nil {
			return err
		}
		stage, err := readClipboardStage(ctx, tx, k.Peer)
		defer clear(stage.Secret[:])
		if err != nil {
			return err
		}
		if !stage.PeerConfirmed || !sameClipboardStage(stage, k) {
			return ErrClipboardKeyStageConflict
		}
		return nil
	}
	var active ClipboardPeerKey
	defer clear(active.Secret[:])
	active.Peer = k.Peer
	var sealed []byte
	err := tx.QueryRowContext(ctx, "SELECT generation,trust_epoch,exchange_id,expires_at,sealed_key FROM clipboard_peer_keys WHERE node_id=?", k.Peer).Scan(&active.Generation, &active.TrustEpoch, &active.ExchangeID, &active.ExpiresAt, &sealed)
	if err != nil {
		return err
	}
	defer clear(sealed)
	if !active.valid() {
		return ErrClipboardPeerKeyInvalid
	}
	if err = openClipboardPeerKey(&active, sealed); err != nil {
		return err
	}
	expected := clipboardCommitActive(k)
	defer clear(expected.Secret[:])
	if !sameClipboardActive(active, expected) {
		return ErrClipboardKeyStageConflict
	}
	return nil
}

// PrepareClipboardKeyCommit durably fences reads of the old active key before
// any commit proof is sent. Only the exact confirmed stage is eligible. An
// interrupted same-epoch commit must be recovered, not rolled back or silently
// replaced, even after expiry. Explicit trust epoch change invalidates it.
func (s *Store) PrepareClipboardKeyCommit(ctx context.Context, peer network.NodeID, epoch uint64, id string) (result network.ClipboardKeyCommit, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			clear(result.Stage.Secret[:])
			result = network.ClipboardKeyCommit{}
		}
	}()
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if err = clipboardKeyTrust(ctx, tx, peer, epoch); err != nil {
		return result, err
	}
	old, err := readClipboardCommit(ctx, tx, peer)
	defer clear(old.Stage.Secret[:])
	if err == nil {
		if old.Stage.ExchangeID == id {
			if old.Stage.LocalEpoch != epoch {
				return result, network.ErrEpoch
			}
			if err = checkClipboardCommit(ctx, tx, old); err != nil {
				return result, err
			}
			if err = tx.Commit(); err != nil {
				return result, err
			}
			return old, nil
		}
		// Preserve authenticated confirmed metadata before replacing the
		// journal, including existing pre-upgrade confirmed records.
		if old.State == network.ClipboardKeyCommitConfirmed {
			if err = archiveClipboardConfirmed(ctx, tx, old); err != nil {
				return result, err
			}
		}
		if old.Stage.LocalEpoch == epoch && old.State != network.ClipboardKeyCommitConfirmed {
			return result, ErrClipboardKeyCommitPending
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	k, err := readClipboardStage(ctx, tx, peer)
	defer clear(k.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return result, err
	}
	if k.LocalEpoch != epoch || k.ExchangeID != id || !k.PeerConfirmed {
		return result, ErrClipboardKeyStageConflict
	}
	c := network.ClipboardKeyCommit{Stage: k, State: network.ClipboardKeyPrepared}
	defer clear(c.Stage.Secret[:])
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return result, err
	}
	if err = writeClipboardCommit(ctx, tx, c); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	return c, nil
}

// PromoteClipboardKeyCommit atomically installs the exact prepared candidate
// and records local commit progress. Reads remain fenced until peer proof.
// There is no automatic rollback; a lost receipt is recovered idempotently.
func (s *Store) PromoteClipboardKeyCommit(ctx context.Context, k network.ClipboardKeyStage) error {
	defer clear(k.Secret[:])
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := readClipboardCommit(ctx, tx, k.Peer)
	defer clear(c.Stage.Secret[:])
	if err != nil {
		return err
	}
	if !sameClipboardStage(c.Stage, k) {
		return ErrClipboardKeyStageConflict
	}
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return err
	}
	if c.State >= network.ClipboardKeyCommitted {
		return tx.Commit()
	}
	active := clipboardCommitActive(c.Stage)
	defer clear(active.Secret[:])
	sealed, err := sealClipboardPeerKey(active)
	if err != nil {
		return err
	}
	defer clear(sealed)
	if err = ctx.Err(); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_peer_keys(node_id,generation,trust_epoch,exchange_id,expires_at,sealed_key)
VALUES(?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET generation=excluded.generation,trust_epoch=excluded.trust_epoch,exchange_id=excluded.exchange_id,expires_at=excluded.expires_at,sealed_key=excluded.sealed_key`, active.Peer, active.Generation, active.TrustEpoch, active.ExchangeID, active.ExpiresAt, sealed)
	if err != nil {
		return err
	}
	c.State = network.ClipboardKeyCommitted
	if err = writeClipboardCommit(ctx, tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordClipboardKeyCommitPeer is a local transition for the authenticated
// runtime only, after a matching committed proof from the peer. It cannot
// prove a malicious remote endpoint actually wrote its disk.
func (s *Store) RecordClipboardKeyCommitPeer(ctx context.Context, k network.ClipboardKeyStage) error {
	defer clear(k.Secret[:])
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := readClipboardCommit(ctx, tx, k.Peer)
	defer clear(c.Stage.Secret[:])
	if err != nil {
		return err
	}
	if !sameClipboardStage(c.Stage, k) || c.State < network.ClipboardKeyCommitted {
		return ErrClipboardKeyStageConflict
	}
	if err = checkClipboardCommit(ctx, tx, c); err != nil {
		return err
	}
	if c.State != network.ClipboardKeyCommitConfirmed {
		c.State = network.ClipboardKeyCommitConfirmed
		if err = writeClipboardCommit(ctx, tx, c); err != nil {
			return err
		}
	}
	if err = archiveClipboardConfirmed(ctx, tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

// A protocol-owned peer cannot be updated by the older local Put method.
func clipboardCommitRejectLegacyPut(ctx context.Context, tx identityTx, peer network.NodeID) error {
	var one int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM clipboard_key_commits WHERE node_id=?", peer).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrClipboardKeyCommitPending
}
func clipboardCommitGuardStage(ctx context.Context, tx identityTx, k network.ClipboardKeyStage) error {
	defer clear(k.Secret[:])
	c, err := readClipboardCommit(ctx, tx, k.Peer)
	defer clear(c.Stage.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.Stage.ExchangeID == k.ExchangeID && !sameClipboardStage(c.Stage, k) {
		return ErrClipboardKeyStageConflict
	}
	if c.Stage.LocalEpoch == k.LocalEpoch && c.State != network.ClipboardKeyCommitConfirmed && !sameClipboardStage(c.Stage, k) {
		return ErrClipboardKeyCommitPending
	}
	return nil
}

func clipboardCommitGuardRead(ctx context.Context, tx identityTx, k ClipboardPeerKey) error {
	defer clear(k.Secret[:])
	c, err := readClipboardCommit(ctx, tx, k.Peer)
	defer clear(c.Stage.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.State != network.ClipboardKeyCommitConfirmed {
		return ErrClipboardKeyCommitPending
	}
	expected := clipboardCommitActive(c.Stage)
	defer clear(expected.Secret[:])
	if !sameClipboardActive(k, expected) {
		return ErrClipboardKeyStageConflict
	}
	return nil
}

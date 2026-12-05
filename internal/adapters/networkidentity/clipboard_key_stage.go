package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

var ErrClipboardKeyStageConflict = errors.New("clipboard_key_stage_conflict")

const clipboardStageEnvelope = "AIH-CLIPBOARD-KEY-STAGE-1\x00"

func validClipboardStage(k network.ClipboardKeyStage) bool {
	id, err := hex.DecodeString(k.ExchangeID)
	return err == nil && len(id) == 16 && hex.EncodeToString(id) == k.ExchangeID &&
		!bytes.Equal(id, make([]byte, 16)) && k.LocalEpoch > 0 && k.LocalEpoch <= 1<<62 &&
		k.PeerEpoch > 0 && k.PeerEpoch <= 1<<62 && k.LocalGeneration > 0 &&
		k.LocalGeneration <= 1<<62 && k.PeerGeneration > 0 && k.PeerGeneration <= 1<<62 &&
		k.ExpiresAt > 0
}

func clipboardStageBinding(k network.ClipboardKeyStage) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("aih-clipboard-key-stage/1\x00%s\x00%d\x00%d\x00%d\x00%d\x00%s\x00%d\x00%t",
		k.Peer, k.LocalEpoch, k.PeerEpoch, k.LocalGeneration, k.PeerGeneration, k.ExchangeID, k.ExpiresAt, k.PeerConfirmed)))
}
func sealClipboardStage(k network.ClipboardKeyStage) ([]byte, error) {
	var raw [64]byte
	defer clear(raw[:])
	copy(raw[:32], k.Secret[:])
	binding := clipboardStageBinding(k)
	copy(raw[32:], binding[:])
	sealed, err := protectKey(raw[:])
	if err != nil {
		return nil, err
	}
	return append([]byte(clipboardStageEnvelope), sealed...), nil
}
func openClipboardStage(k *network.ClipboardKeyStage, sealed []byte) error {
	if !bytes.HasPrefix(sealed, []byte(clipboardStageEnvelope)) || len(sealed) > 65536+len(clipboardStageEnvelope) {
		return ErrClipboardPeerKeyInvalid
	}
	raw, err := unprotectKey(bytes.Clone(sealed[len(clipboardStageEnvelope):]))
	if err != nil {
		return ErrClipboardPeerKeyInvalid
	}
	defer clear(raw)
	binding := clipboardStageBinding(*k)
	if len(raw) != 64 || subtle.ConstantTimeCompare(raw[32:], binding[:]) != 1 {
		return ErrClipboardPeerKeyInvalid
	}
	copy(k.Secret[:], raw[:32])
	if k.Secret == [32]byte{} {
		return ErrClipboardPeerKeyInvalid
	}
	return nil
}

func readClipboardStage(ctx context.Context, tx identityTx, peer network.NodeID) (k network.ClipboardKeyStage, err error) {
	defer func() {
		if err != nil {
			clear(k.Secret[:])
			k = network.ClipboardKeyStage{}
		}
	}()
	k.Peer = peer
	var sealed []byte
	err = tx.QueryRowContext(ctx, `SELECT local_epoch,peer_epoch,local_generation,peer_generation,exchange_id,expires_at,peer_confirmed,sealed_key FROM clipboard_key_stages WHERE node_id=?`, peer).Scan(&k.LocalEpoch, &k.PeerEpoch, &k.LocalGeneration, &k.PeerGeneration, &k.ExchangeID, &k.ExpiresAt, &k.PeerConfirmed, &sealed)
	if err != nil {
		return k, err
	}
	defer clear(sealed)
	if !validClipboardStage(k) {
		return k, ErrClipboardPeerKeyInvalid
	}
	if err = rejectIndexedLiveExchange(ctx, tx, peer, k.ExchangeID); err != nil {
		return k, err
	}
	if err = checkClipboardExchangeHistory(ctx, tx, peer, k.ExchangeID); err != nil {
		return k, err
	}
	err = openClipboardStage(&k, sealed)
	return k, err
}

func currentClipboardStageCAS(ctx context.Context, tx identityTx, k network.ClipboardKeyStage) error {
	if err := clipboardKeyTrust(ctx, tx, k.Peer, k.LocalEpoch); err != nil {
		return err
	}
	if k.ExpiresAt <= time.Now().Unix() {
		return ErrClipboardPeerKeyExpired
	}
	var prior uint64
	var id string
	err := tx.QueryRowContext(ctx, "SELECT generation,exchange_id FROM clipboard_peer_keys WHERE node_id=?", k.Peer).Scan(&prior, &id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if e := rejectIndexedLiveExchange(ctx, tx, k.Peer, id); e != nil {
			return e
		}
	}
	if prior >= 1<<62 || k.LocalGeneration != prior+1 || id == k.ExchangeID {
		return ErrClipboardPeerKeyVersion
	}
	return nil
}

func sameClipboardStage(a, b network.ClipboardKeyStage) bool {
	sameSecret := subtle.ConstantTimeCompare(a.Secret[:], b.Secret[:]) == 1
	clear(a.Secret[:])
	clear(b.Secret[:])
	a.PeerConfirmed = false
	b.PeerConfirmed = false
	return sameSecret && a == b
}
func writeClipboardStage(ctx context.Context, tx identityTx, k network.ClipboardKeyStage) error {
	sealed, err := sealClipboardStage(k)
	if err != nil {
		return err
	}
	defer clear(sealed)
	if err = ctx.Err(); err != nil {
		return err
	}
	if k.ExpiresAt <= time.Now().Unix() {
		return ErrClipboardPeerKeyExpired
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_key_stages(node_id,local_epoch,peer_epoch,local_generation,peer_generation,exchange_id,expires_at,peer_confirmed,sealed_key)
VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET local_epoch=excluded.local_epoch,peer_epoch=excluded.peer_epoch,local_generation=excluded.local_generation,peer_generation=excluded.peer_generation,exchange_id=excluded.exchange_id,expires_at=excluded.expires_at,peer_confirmed=excluded.peer_confirmed,sealed_key=excluded.sealed_key`, k.Peer, k.LocalEpoch, k.PeerEpoch, k.LocalGeneration, k.PeerGeneration, k.ExchangeID, k.ExpiresAt, k.PeerConfirmed, sealed)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// StageClipboardPeerKey reserves one candidate per peer, without changing
// the active key. An exact retry is idempotent, preserving confirmation.
// A conflicting unexpired candidate for the same local epoch and generation
// cannot be overwritten. Expiry, explicit trust epoch change or an advanced
// active generation permits a fresh candidate; this is not an abort protocol
// or a complete persistent replay history.
func (s *Store) StageClipboardPeerKey(ctx context.Context, k network.ClipboardKeyStage) error {
	defer clear(k.Secret[:])
	if !validClipboardStage(k) || k.PeerConfirmed || k.Secret == [32]byte{} {
		return ErrClipboardPeerKeyInvalid
	}
	if k.ExpiresAt > time.Now().Add(clipboardPeerKeyMaxLifetime).Unix() {
		return ErrClipboardPeerKeyExpired
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = currentClipboardStageCAS(ctx, tx, k); err != nil {
		return err
	}
	if err = clipboardCommitGuardStage(ctx, tx, k); err != nil {
		return err
	}
	old, err := readClipboardStage(ctx, tx, k.Peer)
	defer clear(old.Secret[:])
	if err == nil {
		if sameClipboardStage(old, k) {
			return tx.Commit()
		}
		if old.ExchangeID == k.ExchangeID || (old.LocalEpoch == k.LocalEpoch && old.LocalGeneration == k.LocalGeneration && old.ExpiresAt > time.Now().Unix()) {
			return ErrClipboardKeyStageConflict
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = reserveClipboardExchange(ctx, tx, k.Peer, k.ExchangeID); err != nil {
		return err
	}
	return writeClipboardStage(ctx, tx, k)
}

// GetStagedClipboardPeerKey rechecks scope, local trust epoch, expiry and
// active-key CAS in one local transaction. It never returns an active key.
func (s *Store) GetStagedClipboardPeerKey(ctx context.Context, peer network.NodeID, epoch uint64) (result network.ClipboardKeyStage, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			clear(result.Secret[:])
			result = network.ClipboardKeyStage{}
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
	k, err := readClipboardStage(ctx, tx, peer)
	defer clear(k.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return result, err
	}
	if k.LocalEpoch != epoch {
		return result, network.ErrEpoch
	}
	if err = currentClipboardStageCAS(ctx, tx, k); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	if k.ExpiresAt <= time.Now().Unix() {
		return result, ErrClipboardPeerKeyExpired
	}
	return k, nil
}

// RecordClipboardStagePeerConfirmation is a local CAS transition, intended
// only for the authenticated runtime after verifying matching peer proof.
// It cannot itself attest a remote database write or enable active use.
func (s *Store) RecordClipboardStagePeerConfirmation(ctx context.Context, k network.ClipboardKeyStage) error {
	defer clear(k.Secret[:])
	if !validClipboardStage(k) || k.Secret == [32]byte{} {
		return ErrClipboardPeerKeyInvalid
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = currentClipboardStageCAS(ctx, tx, k); err != nil {
		return err
	}
	old, err := readClipboardStage(ctx, tx, k.Peer)
	defer clear(old.Secret[:])
	if errors.Is(err, sql.ErrNoRows) {
		return ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return err
	}
	if !sameClipboardStage(old, k) {
		return ErrClipboardKeyStageConflict
	}
	if old.PeerConfirmed {
		return tx.Commit()
	}
	old.PeerConfirmed = true
	return writeClipboardStage(ctx, tx, old)
}

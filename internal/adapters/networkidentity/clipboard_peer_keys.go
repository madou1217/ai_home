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

var (
	ErrClipboardPeerKeyMissing = errors.New("clipboard_peer_key_missing")
	ErrClipboardPeerKeyVersion = errors.New("clipboard_peer_key_version_conflict")
	ErrClipboardPeerKeyInvalid = errors.New("clipboard_peer_key_invalid")
	ErrClipboardPeerKeyExpired = errors.New("clipboard_peer_key_expired")
)

const clipboardPeerKeyMaxLifetime = 90 * 24 * time.Hour
const clipboardPeerKeyEnvelope = "AIH-CLIPBOARD-PEER-KEY-1\x00"

// ClipboardPeerKey is local durable material, NOT a TLS exporter key. Only
// a future explicitly authorized and confirmed exchange may provision it.
// Epoch is local to this installation. Generation never resets after revoke.
// The caller owns Secret, must not log it, and must clear it when no longer
// needed. JSON serialization deliberately excludes it.
type ClipboardPeerKey struct {
	Peer       network.NodeID
	Generation uint64
	TrustEpoch uint64
	ExchangeID string
	ExpiresAt  int64    // Unix seconds
	Secret     [32]byte `json:"-"`
}

func (k ClipboardPeerKey) valid() bool {
	id, err := hex.DecodeString(k.ExchangeID)
	return err == nil && len(id) == 16 && hex.EncodeToString(id) == k.ExchangeID &&
		k.Generation > 0 && k.Generation <= 1<<62 &&
		k.TrustEpoch > 0 && k.TrustEpoch <= 1<<62 && k.ExpiresAt > 0
}

func clipboardKeyTrust(ctx context.Context, tx identityTx, peer network.NodeID, epoch uint64) error {
	r, err := queryTrust(ctx, tx, peer)
	if err != nil {
		return err
	}
	if r.State == network.Revoked {
		return network.ErrRevoked
	}
	if r.State != network.Trusted {
		return network.ErrTrust
	}
	if !r.AllowedServices[network.ClipboardSyncKeyService] {
		return network.ErrService
	}
	if r.Epoch != epoch {
		return network.ErrEpoch
	}
	return nil
}

// Bind the protected material to the local peer and complete record metadata.
// Windows uses the existing current-user DPAPI primitive (64 byte input).
// Darwin/Linux use the same private-file policy as identity.db; this digest
// detects accidental record mismatches, not a malicious same-user DB writer.
func clipboardKeyBinding(k ClipboardPeerKey) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("aih-clipboard-peer-key/1\x00%s\x00%d\x00%d\x00%s\x00%d",
		k.Peer, k.Generation, k.TrustEpoch, k.ExchangeID, k.ExpiresAt)))
}

func sealClipboardPeerKey(k ClipboardPeerKey) ([]byte, error) {
	var raw [64]byte
	defer clear(raw[:])
	copy(raw[:32], k.Secret[:])
	binding := clipboardKeyBinding(k)
	copy(raw[32:], binding[:])
	sealed, err := protectKey(raw[:])
	if err != nil {
		return nil, err
	}
	return append([]byte(clipboardPeerKeyEnvelope), sealed...), nil
}

func openClipboardPeerKey(k *ClipboardPeerKey, sealed []byte) error {
	if !bytes.HasPrefix(sealed, []byte(clipboardPeerKeyEnvelope)) || len(sealed) > 65536+len(clipboardPeerKeyEnvelope) {
		return ErrClipboardPeerKeyInvalid
	}
	// Clone so that clearing the Unix plaintext result does not alias
	// an input buffer owned by the SQL driver.
	raw, err := unprotectKey(bytes.Clone(sealed[len(clipboardPeerKeyEnvelope):]))
	if err != nil {
		return ErrClipboardPeerKeyInvalid
	}
	defer clear(raw)
	binding := clipboardKeyBinding(*k)
	if len(raw) != 64 || subtle.ConstantTimeCompare(raw[32:], binding[:]) != 1 {
		return ErrClipboardPeerKeyInvalid
	}
	copy(k.Secret[:], raw[:32])
	if k.Secret == [32]byte{} {
		return ErrClipboardPeerKeyInvalid
	}
	return nil
}

// PutClipboardPeerKey stores only a caller-provided durable secret, never
// derives one from the device private key or a TLS exporter. It requires a
// fresh generation and matching current trust in the same SQLite transaction.
// This is local CAS, not a distributed exchange/acknowledgement protocol.
func (s *Store) PutClipboardPeerKey(ctx context.Context, k ClipboardPeerKey, expected uint64) error {
	defer clear(k.Secret[:])
	if !k.valid() || k.Secret == [32]byte{} {
		return ErrClipboardPeerKeyInvalid
	}
	if expected >= 1<<62 || k.Generation != expected+1 {
		return ErrClipboardPeerKeyVersion
	}
	now := time.Now()
	if k.ExpiresAt <= now.Unix() || k.ExpiresAt > now.Add(clipboardPeerKeyMaxLifetime).Unix() {
		return ErrClipboardPeerKeyExpired
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = clipboardKeyTrust(ctx, tx, k.Peer, k.TrustEpoch); err != nil {
		return err
	}
	if err = clipboardCommitRejectLegacyPut(ctx, tx, k.Peer); err != nil {
		return err
	}
	var prior uint64
	var priorID string
	err = tx.QueryRowContext(ctx, "SELECT generation,exchange_id FROM clipboard_peer_keys WHERE node_id=?", k.Peer).Scan(&prior, &priorID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if e := rejectIndexedLiveExchange(ctx, tx, k.Peer, priorID); e != nil {
			return e
		}
	}
	if prior != expected || (priorID != "" && priorID == k.ExchangeID) {
		return ErrClipboardPeerKeyVersion
	}
	if err = reserveClipboardExchange(ctx, tx, k.Peer, k.ExchangeID); err != nil {
		return err
	}
	sealed, err := sealClipboardPeerKey(k)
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
	_, err = tx.ExecContext(ctx, `INSERT INTO clipboard_peer_keys(node_id,generation,trust_epoch,exchange_id,expires_at,sealed_key)
VALUES(?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET generation=excluded.generation,
trust_epoch=excluded.trust_epoch,exchange_id=excluded.exchange_id,expires_at=excluded.expires_at,sealed_key=excluded.sealed_key`,
		k.Peer, k.Generation, k.TrustEpoch, k.ExchangeID, k.ExpiresAt, sealed)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// GetClipboardPeerKey reads metadata and current trust in the same local
// transaction, and never returns material for a revoked/stale/expired record.
// The caller must also honor its live Channel.Done and current trust; a
// subsequent revoke cannot erase a previously returned key.
func (s *Store) GetClipboardPeerKey(ctx context.Context, peer network.NodeID) (result ClipboardPeerKey, err error) {
	var k ClipboardPeerKey
	defer clear(k.Secret[:])
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			clear(result.Secret[:])
			result = ClipboardPeerKey{}
		}
	}()
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	k.Peer = peer
	var sealed []byte
	err = tx.QueryRowContext(ctx, "SELECT generation,trust_epoch,exchange_id,expires_at,sealed_key FROM clipboard_peer_keys WHERE node_id=?", peer).Scan(&k.Generation, &k.TrustEpoch, &k.ExchangeID, &k.ExpiresAt, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrClipboardPeerKeyMissing
	}
	if err != nil {
		return result, err
	}
	defer clear(sealed)
	if !k.valid() {
		return result, ErrClipboardPeerKeyInvalid
	}
	if err = clipboardKeyTrust(ctx, tx, peer, k.TrustEpoch); err != nil {
		return result, err
	}
	if k.ExpiresAt <= time.Now().Unix() {
		return result, ErrClipboardPeerKeyExpired
	}
	if err = openClipboardPeerKey(&k, sealed); err != nil {
		return result, err
	}
	if err = rejectIndexedLiveExchange(ctx, tx, k.Peer, k.ExchangeID); err != nil {
		return result, err
	}
	if err = checkClipboardExchangeHistory(ctx, tx, k.Peer, k.ExchangeID); err != nil {
		return result, err
	}
	if err = clipboardCommitGuardRead(ctx, tx, k); err != nil {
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

// ClipboardPeerKeyGeneration reports the local CAS generation without
// returning key material. A currently authorized peer may explicitly rotate
// a record that expired or was bound to an earlier trust epoch. A missing
// record has generation zero. This does not reactivate any earlier secret.
func (s *Store) ClipboardPeerKeyGeneration(ctx context.Context, peer network.NodeID, epoch uint64) (generation uint64, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			generation = 0
		}
	}()
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err = clipboardKeyTrust(ctx, tx, peer, epoch); err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, "SELECT generation FROM clipboard_peer_keys WHERE node_id=?", peer).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		generation = 0
	} else if err != nil {
		return 0, err
	} else if generation == 0 || generation > 1<<62 {
		return 0, ErrClipboardPeerKeyInvalid
	}
	return generation, tx.Commit()
}

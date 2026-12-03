// Package clipboarde2ee implements device-only envelope encryption.
// The opaque mailbox server does not depend on this package.
package clipboarde2ee

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

type ConfirmedKeySource interface {
	GetConfirmedClipboardKey(context.Context, network.NodeID) (network.ClipboardKeyStage, error)
}

type Codec struct {
	local network.NodeID
	keys  ConfirmedKeySource
}

func New(local network.NodeID, keys ConfirmedKeySource) (*Codec, error) {
	if !network.ValidNodeID(local) || keys == nil {
		return nil, wire.ErrEnvelope
	}
	return &Codec{local: local, keys: keys}, nil
}
func (c *Codec) load(ctx context.Context, peer network.NodeID) (k network.ClipboardKeyStage, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			clear(k.Secret[:])
			k = network.ClipboardKeyStage{}
		}
	}()
	if !network.ValidNodeID(peer) || peer == c.local {
		return k, wire.ErrEnvelope
	}
	k, err = c.keys.GetConfirmedClipboardKey(ctx, peer)
	if err != nil {
		return k, err
	}
	if k.Peer != peer || !k.PeerConfirmed || k.Secret == [32]byte{} || k.ExpiresAt <= time.Now().Unix() {
		return k, wire.ErrEnvelope
	}
	return k, nil
}
func (c *Codec) recheck(ctx context.Context, prior network.ClipboardKeyStage) error {
	defer clear(prior.Secret[:])
	now, err := c.load(ctx, prior.Peer)
	if err != nil {
		return err
	}
	defer clear(now.Secret[:])
	match := subtle.ConstantTimeCompare(prior.Secret[:], now.Secret[:]) == 1
	clear(prior.Secret[:])
	clear(now.Secret[:])
	if !match || prior != now {
		return wire.ErrEnvelope
	}
	return ctx.Err()
}
func envelopeKey(secret [32]byte, h wire.Header) (key [32]byte, err error) {
	defer clear(secret[:])
	// HKDF domain separates envelope encryption from the exchange proof
	// and opposite direction. Per-envelope authenticated context is unique.
	info := append([]byte("aih-clipboard-e2ee-key/1\x00"), h.Binding()...)
	_, err = io.ReadFull(hkdf.New(sha256.New, secret[:], nil, info), key[:])
	return key, err
}
func (c *Codec) Seal(ctx context.Context, peer network.NodeID, plaintext []byte, ttl time.Duration) (wire.Envelope, error) {
	var id [16]byte
	if _, e := rand.Read(id[:]); e != nil {
		return wire.Envelope{}, e
	}
	return c.SealWithMessageID(ctx, peer, hex.EncodeToString(id[:]), plaintext, ttl)
}

// SealWithMessageID allows an explicit local operator to know the receipt
// ID before submitting a request. It uses a fresh nonce, never deterministic
// encryption. The durable outbox rejects conflicting reuse of an ID.
func (c *Codec) SealWithMessageID(ctx context.Context, peer network.NodeID, id string, plaintext []byte, ttl time.Duration) (result wire.Envelope, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			result = wire.Envelope{}
		}
	}()
	if !wire.ValidMessageID(id) || len(plaintext) == 0 || len(plaintext) > wire.MaxPlaintext || ttl < time.Second || ttl > wire.MaxLifetime {
		return result, wire.ErrEnvelope
	}
	k, err := c.load(ctx, peer)
	if err != nil {
		return result, err
	}
	defer clear(k.Secret[:])
	now := time.Now()
	expires := now.Add(ttl).Unix()
	if k.ExpiresAt < expires {
		expires = k.ExpiresAt
	}
	h := wire.Header{Version: wire.Version, ID: id, Sender: c.local, Recipient: peer, ExchangeID: k.ExchangeID, SenderEpoch: k.LocalEpoch, RecipientEpoch: k.PeerEpoch, SenderGeneration: k.LocalGeneration, RecipientGeneration: k.PeerGeneration, ExpiresAt: expires}
	if err = h.Validate(now); err != nil {
		return result, err
	}
	key, err := envelopeKey(k.Secret, h)
	if err != nil {
		return result, err
	}
	defer clear(key[:])
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return result, err
	}
	nonce := make([]byte, wire.NonceBytes)
	if _, err = rand.Read(nonce); err != nil {
		return result, err
	}
	sealed := aead.Seal(nil, nonce, plaintext, h.Binding())
	if err = c.recheck(ctx, k); err != nil {
		return result, err
	}
	if expires <= time.Now().Unix() {
		return result, wire.ErrEnvelope
	}
	return wire.Envelope{Header: h, Nonce: nonce, Ciphertext: sealed}, nil
}

// Open does not persist, paste or deduplicate plaintext. The caller must
// atomically deduplicate the authenticated ID with application import and
// revalidate current trust at that boundary. No old-key fallback is allowed.
func (c *Codec) Open(ctx context.Context, e wire.Envelope) (plaintext []byte, err error) {
	defer func() {
		if x := ctx.Err(); x != nil {
			err = x
		}
		if err != nil {
			clear(plaintext)
			plaintext = nil
		}
	}()
	if err = e.Validate(time.Now()); err != nil {
		return nil, err
	}
	h := e.Header
	if h.Recipient != c.local {
		return nil, wire.ErrEnvelope
	}
	k, err := c.load(ctx, h.Sender)
	if err != nil {
		return nil, err
	}
	defer clear(k.Secret[:])
	plaintext, err = openWithConfirmedKey(ctx, c.local, k, e)
	if err != nil {
		return nil, err
	}
	if err = c.recheck(ctx, k); err != nil {
		return plaintext, err
	}
	if h.ExpiresAt <= time.Now().Unix() {
		return plaintext, wire.ErrEnvelope
	}
	return plaintext, nil
}

// VerifyInboxEnvelope authenticates an envelope without retaining plaintext.
// The caller must hold a transaction fencing key and trust changes and
// must supply only a currently confirmed key from that transaction.
func VerifyInboxEnvelope(ctx context.Context, local network.NodeID, k network.ClipboardKeyStage, e wire.Envelope) error {
	defer clear(k.Secret[:])
	plaintext, err := openWithConfirmedKey(ctx, local, k, e)
	defer clear(plaintext)
	return err
}

// VerifyOutboxEnvelope validates the sender direction against a confirmed
// local key inside the caller's durable trust/key transaction.
func VerifyOutboxEnvelope(ctx context.Context, local network.NodeID, k network.ClipboardKeyStage, e wire.Envelope) error {
	defer clear(k.Secret[:])
	if e.Header.Sender != local || e.Header.Recipient != k.Peer {
		return wire.ErrEnvelope
	}
	// Express the same authenticated header in recipient orientation.
	recipient := k.Peer
	k.Peer = local
	k.LocalEpoch, k.PeerEpoch = k.PeerEpoch, k.LocalEpoch
	k.LocalGeneration, k.PeerGeneration = k.PeerGeneration, k.LocalGeneration
	plaintext, err := openWithConfirmedKey(ctx, recipient, k, e)
	defer clear(plaintext)
	return err
}

func openWithConfirmedKey(ctx context.Context, local network.NodeID, k network.ClipboardKeyStage, e wire.Envelope) (plaintext []byte, err error) {
	defer clear(k.Secret[:])
	defer func() {
		if x := ctx.Err(); x != nil {
			err = x
		}
		if err != nil {
			clear(plaintext)
			plaintext = nil
		}
	}()
	if err = e.Validate(time.Now()); err != nil {
		return nil, err
	}
	h := e.Header
	if h.Recipient != local || k.Peer != h.Sender || !k.PeerConfirmed || k.Secret == [32]byte{} || k.ExpiresAt <= time.Now().Unix() {
		return nil, wire.ErrEnvelope
	}
	if h.ExchangeID != k.ExchangeID || h.SenderEpoch != k.PeerEpoch || h.RecipientEpoch != k.LocalEpoch || h.SenderGeneration != k.PeerGeneration || h.RecipientGeneration != k.LocalGeneration || h.ExpiresAt > k.ExpiresAt {
		return nil, wire.ErrEnvelope
	}
	key, err := envelopeKey(k.Secret, h)
	if err != nil {
		return nil, err
	}
	defer clear(key[:])
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return nil, err
	}
	plaintext, err = aead.Open(nil, e.Nonce, e.Ciphertext, h.Binding())
	if err != nil {
		return nil, wire.ErrEnvelope
	}

	if h.ExpiresAt <= time.Now().Unix() {
		return plaintext, wire.ErrEnvelope
	}
	return plaintext, nil
}

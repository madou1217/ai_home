package networkfabric

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

var ErrClipboardKeyExchange = errors.New("clipboard_key_exchange_invalid")

const clipboardExchangeTimeout = 15 * time.Second
const clipboardExchangeLifetime = 30 * 24 * time.Hour

// ClipboardKeyProposal is a negotiated candidate, NOT an active durable key.
// Neither endpoint may activate it from this result alone: an interrupted
// final receipt can leave asymmetric outcomes. A later durable staging and
// recovery protocol must confirm both stores before enabling usage.
// The caller owns Secret and must clear it when no longer needed.
type ClipboardKeyProposal struct {
	Peer                            network.NodeID
	LocalEpoch, PeerEpoch           uint64
	LocalGeneration, PeerGeneration uint64
	ExchangeID                      string
	ExpiresAt                       int64
	Secret                          [32]byte `json:"-"`
}

// NegotiateClipboardKeyProposal owns and closes a dedicated authenticated
// channel. Both endpoints must explicitly participate, passing their local
// expected durable CAS generation (zero if absent). It does not read or write
// durable storage, grant trust, or expose a production listener. The caller
// must subsequently recheck trust and CAS in the durable protocol. Peer
// epoch/generation are authenticated claims, not evidence of a remote DB commit.
func (c *Channel) NegotiateClipboardKeyProposal(ctx context.Context, expected uint64) (result ClipboardKeyProposal, err error) {
	if c == nil || c.manager == nil || c.tls == nil {
		return result, net.ErrClosed
	}
	if c.service != ClipboardSyncKeyService {
		return result, network.ErrService
	}
	if !c.clipboardExchangeUsed.CompareAndSwap(false, true) {
		return result, ErrClipboardKeyExchange
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, clipboardExchangeTimeout)
	defer cancel()
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			clear(result.Secret[:])
			result = ClipboardKeyProposal{}
		}
	}()
	if expected >= 1<<62 {
		return result, ErrClipboardKeyExchange
	}
	keys, err := c.DeriveClipboardSyncSessionKeys(ctx)
	if err != nil {
		return result, err
	}
	defer clear(keys.Send[:])
	defer clear(keys.Receive[:])
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return result, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()

	// Fixed-size, versioned transcript: the TLS initiator supplies fresh
	// random durable material; both endpoints bind their local epoch and
	// next generation, ID and expiry. TLS encrypts the offer. The HMAC
	// proofs use the proposal secret and the direction-specific exporter
	// only as transcript binding, never as persistent key material.
	var offer [73]byte    // version, epoch, next generation, expiry, ID, secret
	var response [17]byte // version, epoch, next generation
	defer clear(offer[:])
	var proof [32]byte
	defer clear(proof[:])
	if !c.incoming {
		offer[0] = 1
		binary.BigEndian.PutUint64(offer[1:9], c.epoch)
		binary.BigEndian.PutUint64(offer[9:17], expected+1)
		binary.BigEndian.PutUint64(offer[17:25], uint64(time.Now().Add(clipboardExchangeLifetime).Unix()))
		if _, err = rand.Read(offer[25:]); err != nil {
			return result, err
		}
		if err = clipboardExchangeWrite(c, offer[:]); err != nil {
			return result, err
		}
		if _, err = io.ReadFull(c, response[:]); err != nil {
			return result, err
		}
		if !validClipboardExchangeVersion(response[:]) {
			return result, ErrClipboardKeyExchange
		}
		if err = clipboardExchangeReadProof(c, &proof, offer[:], response[:], keys.Receive[:], 1); err != nil {
			return result, err
		}
		if err = clipboardExchangeSendProof(c, offer[:], response[:], keys.Send[:], 2); err != nil {
			return result, err
		}
		if err = clipboardExchangeReadProof(c, &proof, offer[:], response[:], keys.Receive[:], 3); err != nil {
			return result, err
		}
	} else {
		if _, err = io.ReadFull(c, offer[:]); err != nil {
			return result, err
		}
		if !validClipboardExchangeOffer(offer[:]) {
			return result, ErrClipboardKeyExchange
		}
		response[0] = 1
		binary.BigEndian.PutUint64(response[1:9], c.epoch)
		binary.BigEndian.PutUint64(response[9:17], expected+1)
		if err = clipboardExchangeWrite(c, response[:]); err != nil {
			return result, err
		}
		if err = clipboardExchangeSendProof(c, offer[:], response[:], keys.Send[:], 1); err != nil {
			return result, err
		}
		if err = clipboardExchangeReadProof(c, &proof, offer[:], response[:], keys.Receive[:], 2); err != nil {
			return result, err
		}
		// Recheck current authorization before the final receipt.
		if err = c.recheckClipboardExchange(ctx); err != nil {
			return result, err
		}
		if err = clipboardExchangeSendProof(c, offer[:], response[:], keys.Send[:], 3); err != nil {
			return result, err
		}
	}
	if !validClipboardExchangeOffer(offer[:]) {
		return result, ErrClipboardKeyExchange
	}
	if err = c.recheckClipboardExchange(ctx); err != nil {
		return result, err
	}
	local, remote := offer[:17], response[:]
	if c.incoming {
		local, remote = response[:], offer[:17]
	}
	result.Peer = c.peer
	result.LocalEpoch = binary.BigEndian.Uint64(local[1:9])
	result.PeerEpoch = binary.BigEndian.Uint64(remote[1:9])
	result.LocalGeneration = binary.BigEndian.Uint64(local[9:17])
	result.PeerGeneration = binary.BigEndian.Uint64(remote[9:17])
	result.ExchangeID = hex.EncodeToString(offer[25:41])
	result.ExpiresAt = int64(binary.BigEndian.Uint64(offer[17:25]))
	copy(result.Secret[:], offer[41:])
	return result, nil
}

func (c *Channel) recheckClipboardExchange(ctx context.Context) error {
	keys, err := c.DeriveClipboardSyncSessionKeys(ctx)
	clear(keys.Send[:])
	clear(keys.Receive[:])
	return err
}

func validClipboardExchangeVersion(p []byte) bool {
	epoch := binary.BigEndian.Uint64(p[1:9])
	generation := binary.BigEndian.Uint64(p[9:17])
	return p[0] == 1 && epoch > 0 && epoch <= 1<<62 &&
		generation > 0 && generation <= 1<<62
}

func validClipboardExchangeOffer(p []byte) bool {
	if !validClipboardExchangeVersion(p) {
		return false
	}
	now := time.Now()
	expiry := int64(binary.BigEndian.Uint64(p[17:25]))
	return expiry > now.Unix() && expiry <= now.Add(90*24*time.Hour).Unix() &&
		!allClipboardExchangeZero(p[25:41]) && !allClipboardExchangeZero(p[41:73])
}

func allClipboardExchangeZero(p []byte) bool {
	var v byte
	for _, b := range p {
		v |= b
	}
	return v == 0
}

func clipboardExchangeWrite(w io.Writer, p []byte) error {
	n, err := w.Write(p)
	if err == nil && n != len(p) {
		return io.ErrShortWrite
	}
	return err
}

func clipboardExchangeProof(offer, response, binding []byte, phase byte) []byte {
	m := hmac.New(sha256.New, offer[41:73])
	m.Write([]byte("aih-clipboard-key-proposal/1\x00"))
	m.Write([]byte{phase})
	m.Write(binding)
	m.Write(offer[:41])
	m.Write(response)
	return m.Sum(nil)
}

func clipboardExchangeSendProof(w io.Writer, offer, response, binding []byte, phase byte) error {
	p := clipboardExchangeProof(offer, response, binding, phase)
	defer clear(p)
	return clipboardExchangeWrite(w, p)
}

func clipboardExchangeReadProof(r io.Reader, proof *[32]byte, offer, response, binding []byte, phase byte) error {
	if _, err := io.ReadFull(r, proof[:]); err != nil {
		return err
	}
	want := clipboardExchangeProof(offer, response, binding, phase)
	defer clear(want)
	if !hmac.Equal(want, proof[:]) {
		return ErrClipboardKeyExchange
	}
	return nil
}

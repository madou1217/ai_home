package networkfabric

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// ClipboardKeyStageStore owns durable, inactive candidate records.
type ClipboardKeyStageStore interface {
	GetStagedClipboardPeerKey(context.Context, network.NodeID, uint64) (network.ClipboardKeyStage, error)
	RecordClipboardStagePeerConfirmation(context.Context, network.ClipboardKeyStage) error
}

// Stage converts a negotiated proposal to an inactive candidate. Storing it
// requires the local store's scope/epoch/active generation CAS.
func (p ClipboardKeyProposal) Stage() network.ClipboardKeyStage {
	defer clear(p.Secret[:])
	return network.ClipboardKeyStage{Peer: p.Peer, LocalEpoch: p.LocalEpoch, PeerEpoch: p.PeerEpoch, LocalGeneration: p.LocalGeneration, PeerGeneration: p.PeerGeneration, ExchangeID: p.ExchangeID, ExpiresAt: p.ExpiresAt, Secret: p.Secret}
}

// ConfirmClipboardKeyStage owns a fresh dedicated channel. Both endpoints
// read their own durable candidate, prove possession on the new TLS exporter,
// and record peer confirmation locally only after a matching proof. A lost
// reply can leave asymmetric confirmation; repeat on a fresh channel to
// recover. Neither result nor recorded state permits activation. An honest
// peer reads its database, but a proof cannot attest a malicious peer's disk.
func (c *Channel) ConfirmClipboardKeyStage(ctx context.Context) (err error) {
	if c == nil || c.manager == nil || c.tls == nil {
		return net.ErrClosed
	}
	if c.service != ClipboardSyncKeyService {
		return network.ErrService
	}
	if !c.clipboardExchangeUsed.CompareAndSwap(false, true) {
		return ErrClipboardKeyExchange
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, clipboardExchangeTimeout)
	defer cancel()
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
	}()
	// Use the manager's own identity store, never a caller-supplied unrelated DB.
	store, ok := c.manager.store.(ClipboardKeyStageStore)
	if !ok {
		return ErrClipboardKeyExchange
	}
	keys, err := c.DeriveClipboardSyncSessionKeys(ctx)
	if err != nil {
		return err
	}
	defer clear(keys.Send[:])
	defer clear(keys.Receive[:])
	k, err := store.GetStagedClipboardPeerKey(ctx, c.peer, c.epoch)
	if err != nil {
		return err
	}
	defer clear(k.Secret[:])
	id, err := hex.DecodeString(k.ExchangeID)
	if err != nil || len(id) != 16 || k.Peer != c.peer || k.LocalEpoch != c.epoch || k.Secret == [32]byte{} || k.ExpiresAt <= time.Now().Unix() {
		return ErrClipboardKeyExchange
	}
	var transcript [57]byte // version + ID + expiry + ordered epochs/generations
	transcript[0] = 1
	copy(transcript[1:17], id)
	binary.BigEndian.PutUint64(transcript[17:25], uint64(k.ExpiresAt))
	a, b, x, y := k.LocalEpoch, k.PeerEpoch, k.LocalGeneration, k.PeerGeneration
	if c.incoming {
		a, b, x, y = b, a, y, x
	}
	binary.BigEndian.PutUint64(transcript[25:33], a)
	binary.BigEndian.PutUint64(transcript[33:41], b)
	binary.BigEndian.PutUint64(transcript[41:49], x)
	binary.BigEndian.PutUint64(transcript[49:57], y)
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()
	send := func(binding []byte, phase byte) error {
		p := clipboardStageProof(k.Secret[:], transcript[:], binding, phase)
		defer clear(p)
		return clipboardExchangeWrite(c, p)
	}
	receive := func(binding []byte, phase byte) error {
		var got [32]byte
		defer clear(got[:])
		if _, e := io.ReadFull(c, got[:]); e != nil {
			return e
		}
		p := clipboardStageProof(k.Secret[:], transcript[:], binding, phase)
		defer clear(p)
		if !hmac.Equal(got[:], p) {
			return ErrClipboardKeyExchange
		}
		return nil
	}
	record := func() error {
		if e := c.recheckClipboardExchange(ctx); e != nil {
			return e
		}
		return store.RecordClipboardStagePeerConfirmation(ctx, k)
	}
	if !c.incoming {
		if err = send(keys.Send[:], 1); err != nil {
			return err
		}
		if err = receive(keys.Receive[:], 2); err != nil {
			return err
		}
		if err = record(); err != nil {
			return err
		}
	} else {
		if err = receive(keys.Receive[:], 1); err != nil {
			return err
		}
		if err = record(); err != nil {
			return err
		}
		if err = c.recheckClipboardExchange(ctx); err != nil {
			return err
		}
		if err = send(keys.Send[:], 2); err != nil {
			return err
		}
	}
	return c.recheckClipboardExchange(ctx)
}

func clipboardStageProof(secret, transcript, binding []byte, phase byte) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("aih-clipboard-key-stage-confirm/1\x00"))
	m.Write([]byte{phase})
	m.Write(binding)
	m.Write(transcript)
	return m.Sum(nil)
}

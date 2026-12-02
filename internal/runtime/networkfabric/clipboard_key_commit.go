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

type ClipboardKeyCommitStore interface {
	PrepareClipboardKeyCommit(context.Context, network.NodeID, uint64, string) (network.ClipboardKeyCommit, error)
	PromoteClipboardKeyCommit(context.Context, network.ClipboardKeyStage) error
	RecordClipboardKeyCommitPeer(context.Context, network.ClipboardKeyStage) error
}

// CommitClipboardKeyStage explicitly commits one confirmed exchange on a
// fresh dedicated channel. Each endpoint prepares durably before sending any
// proof. Local key promotion and journal update are atomic; active reads are
// fenced until proof of peer commit. Retry the SAME exchange after uncertain
// delivery. No automatic rollback or production listener is introduced.
func (c *Channel) CommitClipboardKeyStage(ctx context.Context, exchangeID string) (err error) {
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
	store, ok := c.manager.store.(ClipboardKeyCommitStore)
	if !ok {
		return ErrClipboardKeyExchange
	}
	keys, err := c.DeriveClipboardSyncSessionKeys(ctx)
	if err != nil {
		return err
	}
	defer clear(keys.Send[:])
	defer clear(keys.Receive[:])
	commit, err := store.PrepareClipboardKeyCommit(ctx, c.peer, c.epoch, exchangeID)
	if err != nil {
		return err
	}
	defer clear(commit.Stage.Secret[:])
	k := commit.Stage
	defer clear(k.Secret[:])
	id, err := hex.DecodeString(k.ExchangeID)
	if err != nil || len(id) != 16 || k.ExchangeID != exchangeID || k.Peer != c.peer || k.LocalEpoch != c.epoch || !k.PeerConfirmed || k.Secret == [32]byte{} || k.ExpiresAt <= time.Now().Unix() {
		return ErrClipboardKeyExchange
	}
	var transcript [57]byte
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
	send := func(phase byte) error {
		if e := c.recheckClipboardExchange(ctx); e != nil {
			return e
		}
		if k.ExpiresAt <= time.Now().Unix() {
			return ErrClipboardKeyExchange
		}
		p := clipboardCommitProof(k.Secret[:], transcript[:], keys.Send[:], phase)
		defer clear(p)
		return clipboardExchangeWrite(c, p)
	}
	receive := func(phase byte) error {
		var got [32]byte
		defer clear(got[:])
		if _, e := io.ReadFull(c, got[:]); e != nil {
			return e
		}
		p := clipboardCommitProof(k.Secret[:], transcript[:], keys.Receive[:], phase)
		defer clear(p)
		if !hmac.Equal(got[:], p) {
			return ErrClipboardKeyExchange
		}
		return c.recheckClipboardExchange(ctx)
	}
	promote := func() error {
		if e := c.recheckClipboardExchange(ctx); e != nil {
			return e
		}
		return store.PromoteClipboardKeyCommit(ctx, k)
	}
	record := func() error {
		if e := c.recheckClipboardExchange(ctx); e != nil {
			return e
		}
		return store.RecordClipboardKeyCommitPeer(ctx, k)
	}
	if !c.incoming {
		if err = send(1); err != nil {
			return err
		}
		if err = receive(2); err != nil {
			return err
		}
		if err = promote(); err != nil {
			return err
		}
		if err = record(); err != nil {
			return err
		}
		if err = send(3); err != nil {
			return err
		}
		if err = receive(4); err != nil {
			return err
		}
	} else {
		if err = receive(1); err != nil {
			return err
		}
		if err = promote(); err != nil {
			return err
		}
		if err = send(2); err != nil {
			return err
		}
		if err = receive(3); err != nil {
			return err
		}
		if err = record(); err != nil {
			return err
		}
		if err = send(4); err != nil {
			return err
		}
	}
	return c.recheckClipboardExchange(ctx)
}
func clipboardCommitProof(secret, transcript, binding []byte, phase byte) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("aih-clipboard-key-commit/1\x00"))
	m.Write([]byte{phase})
	m.Write(binding)
	m.Write(transcript)
	return m.Sum(nil)
}

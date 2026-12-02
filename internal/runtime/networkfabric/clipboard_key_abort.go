package networkfabric

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"net"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type ClipboardKeyAbortStore interface {
	AbortClipboardKeyStage(context.Context, network.NodeID, uint64, string) error
}

// AbortClipboardKeyStage coordinates two explicitly selected local aborts,
// possibly with different candidate IDs. It owns a new dedicated authenticated
// channel. Each endpoint irreversibly retires its own stage BEFORE sending an
// acknowledgement. A remote message cannot choose which local ID to abort.
// An error can mean the local abort committed but peer receipt is unknown;
// retry the same IDs on a fresh channel. No automatic prepare/commit rollback.
func (c *Channel) AbortClipboardKeyStage(ctx context.Context, localID, peerID string) (err error) {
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
	local, e := hex.DecodeString(localID)
	if e != nil || len(local) != 16 || hex.EncodeToString(local) != localID || allClipboardExchangeZero(local) {
		return ErrClipboardKeyExchange
	}
	peer, e := hex.DecodeString(peerID)
	if e != nil || len(peer) != 16 || hex.EncodeToString(peer) != peerID || allClipboardExchangeZero(peer) {
		return ErrClipboardKeyExchange
	}
	store, ok := c.manager.store.(ClipboardKeyAbortStore)
	if !ok {
		return ErrClipboardKeyExchange
	}
	if err = c.recheckClipboardExchange(ctx); err != nil {
		return err
	}
	// Explicit local action even if remote has a different view. Durable
	// tombstone excludes concurrent Prepare and survives a lost response.
	if err = store.AbortClipboardKeyStage(ctx, c.peer, c.epoch, localID); err != nil {
		return err
	}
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
		var frame [34]byte
		frame[0] = 1
		frame[1] = phase
		copy(frame[2:18], local)
		copy(frame[18:34], peer)
		return clipboardExchangeWrite(c, frame[:])
	}
	receive := func(phase byte) error {
		var got, want [34]byte
		want[0] = 1
		want[1] = phase
		copy(want[2:18], peer)
		copy(want[18:34], local)
		if _, e := io.ReadFull(c, got[:]); e != nil {
			return e
		}
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return ErrClipboardKeyExchange
		}
		return c.recheckClipboardExchange(ctx)
	}
	// TLS protects the fixed, versioned abort receipts; distinct phases
	// prevent reflection. No candidate secret is sent or retained for abort.
	if !c.incoming {
		if err = send(1); err != nil {
			return err
		}
		if err = receive(2); err != nil {
			return err
		}
		if err = send(3); err != nil {
			return err
		}
	} else {
		if err = receive(1); err != nil {
			return err
		}
		if err = send(2); err != nil {
			return err
		}
		if err = receive(3); err != nil {
			return err
		}
	}
	return c.recheckClipboardExchange(ctx)
}

package clipboardruntime

import (
	"context"
	"io"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// A session is owned by exactly one lane for one operation. No concurrent
// streams, automatic reconnect, or replay after an authenticated channel.
const maxBulkSessionChunks = 4096
const bulkSessionIdle = 90 * time.Second

type bulkStreamSession struct {
	ch     *nf.Channel
	stop   func() bool
	chunks int
}

func (s *bulkStreamSession) close() {
	if s.stop != nil {
		s.stop()
	}
	if s.ch != nil {
		s.ch.Close()
	}
}
func (s *bulkStreamSession) send(ctx context.Context, d *nf.Dialer, c n.Candidate, h bulkHeader, chunk []byte, epoch uint64) (bulkReceipt, bool, bool, error) {
	var ack bulkReceipt
	if s.ch == nil {
		ch, e := d.DialPathPinned(ctx, n.Request{Source: c.Source, Target: c.Target, Service: FabricBulkService, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}}, c)
		if e != nil {
			return ack, false, nf.IsPathUnavailable(e), e
		}
		s.ch = ch
		s.stop = context.AfterFunc(ctx, func() { ch.Close() })
	}
	if e := ctx.Err(); e != nil {
		return ack, false, false, e
	}
	if s.ch.Epoch() != epoch {
		return ack, false, false, n.ErrEpoch
	}
	if s.chunks >= maxBulkSessionChunks {
		return ack, false, false, nf.ErrCapacity
	}
	if e := s.ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return ack, false, false, e
	}
	if _, e := s.ch.Write([]byte{1}); e != nil {
		return ack, false, false, e
	}
	ack, sent, _, e := exchangeBulkChunk(s.ch, h, chunk)
	if e == nil {
		s.chunks++
	}
	return ack, sent, false, e
}
func (s *bulkStreamSession) finish(ctx context.Context) error {
	if s.ch == nil {
		return nil
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := s.ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return e
	}
	if _, e := s.ch.Write([]byte{0}); e != nil {
		return e
	}
	var ack [1]byte
	if _, e := io.ReadFull(s.ch, ack[:]); e != nil {
		return e
	}
	if ack[0] != 0 {
		return n.ErrService
	}
	return nil
}

// ReceiveSession is reachable only from a dedicated session listener or relay wire label.
// Each chunk uses the ordinary validated persistent receiver. Closing or
// revoking the authenticated channel aborts the session; no implicit restart.
func (r *BulkReceiver) ReceiveSession(ctx context.Context, s *clipboard.Service, ch *nf.Channel, valid func() bool) error {
	life, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	stop := context.AfterFunc(life, func() { ch.Close() })
	defer stop()
	for i := 0; i <= maxBulkSessionChunks; i++ {
		if e := life.Err(); e != nil {
			return e
		}
		if !valid() {
			return n.ErrEpoch
		}
		if e := ch.SetDeadline(time.Now().Add(bulkSessionIdle)); e != nil {
			return e
		}
		var op [1]byte
		if _, e := io.ReadFull(ch, op[:]); e != nil {
			return e
		}
		if !valid() {
			return n.ErrEpoch
		}
		switch op[0] {
		case 0:
			_, e := ch.Write([]byte{0})
			return e
		case 1:
			if i >= maxBulkSessionChunks {
				return nf.ErrCapacity
			}
			if e := r.Receive(life, s, ch); e != nil {
				return e
			}
		default:
			return n.ErrService
		}
	}
	return nf.ErrCapacity
}

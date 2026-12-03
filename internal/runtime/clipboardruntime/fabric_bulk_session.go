package clipboardruntime

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
const bulkHeartbeatInterval = 10 * time.Second
const bulkHeartbeatChunks = 64
const bulkHeartbeatTimeout = 5 * time.Second

// Idle keepalive is deliberately shorter than the ordinary boundary
// heartbeat, to leave scheduling/RTT margin on short-idle transports.
// The 15-minute session lifetime remains authoritative.
const idleHeartbeatInterval = 5 * time.Second
const maxIdleHeartbeats = 192
const idleHeartbeatMinSpacing = 4 * time.Second

var ErrBulkHeartbeat = errors.New("fabric_bulk_heartbeat_failed")

type bulkStreamSession struct {
	ch                  *nf.Channel
	stop                func() bool
	chunks              int
	heartbeat           bool
	idleHeartbeat       bool
	idleHeartbeats      int
	lastHeartbeat       time.Time
	lastHeartbeatChunks int
	heartbeats          int
	heartbeatMs         int64
}

func (s *bulkStreamSession) close() {
	if s.stop != nil {
		s.stop()
	}
	if s.ch != nil {
		s.ch.Close()
	}
}

// Heartbeats share the authenticated channel, but never overlap a chunk
// exchange. A failure after channel authentication is always terminal.
func (s *bulkStreamSession) ping() error {
	start := time.Now()
	if e := s.ch.SetDeadline(start.Add(bulkHeartbeatTimeout)); e != nil {
		return fmt.Errorf("%w: %v", ErrBulkHeartbeat, e)
	}
	var frame [33]byte
	frame[0] = 2
	if s.idleHeartbeat {
		frame[0] = 3
	}
	if _, e := rand.Read(frame[1:]); e != nil {
		return fmt.Errorf("%w: %v", ErrBulkHeartbeat, e)
	}
	if _, e := s.ch.Write(frame[:]); e != nil {
		return fmt.Errorf("%w: %v", ErrBulkHeartbeat, e)
	}
	var reply [33]byte
	if _, e := io.ReadFull(s.ch, reply[:]); e != nil {
		return fmt.Errorf("%w: %v", ErrBulkHeartbeat, e)
	}
	if !bytes.Equal(reply[:], frame[:]) {
		return ErrBulkHeartbeat
	}
	s.lastHeartbeat = time.Now()
	s.lastHeartbeatChunks = s.chunks
	s.heartbeats++
	s.heartbeatMs += time.Since(start).Milliseconds()
	return nil
}

// Wait for the bulk gate in the lane itself, preserving exclusive framing
// ownership. Never open a new channel merely to keep a queued lane alive.
func (s *bulkStreamSession) waitGate(ctx context.Context, g *BulkGate, validate func() error) error {
	return s.waitIdle(ctx, g.Wait, validate)
}

// waitIdle is called by the lane owner only. The supplied wait must
// return nil on release, or the context error on expiration.
func (s *bulkStreamSession) waitIdle(ctx context.Context, waitFor func(context.Context) error, validate func() error) error {
	if !s.idleHeartbeat || s.ch == nil {
		return waitFor(ctx)
	}
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		select {
		case <-s.ch.Done():
			return ErrBulkHeartbeat
		default:
		}
		due := s.lastHeartbeat.Add(idleHeartbeatInterval)

		wait, cancel := context.WithDeadline(ctx, due)
		e := waitFor(wait)
		cancel()
		if e == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(e, context.DeadlineExceeded) {
			return e
		}
		if e := validate(); e != nil {
			return e
		}
		if e := s.ping(); e != nil {
			return e
		}
		s.idleHeartbeats++
	}
}
func (s *bulkStreamSession) send(ctx context.Context, d *nf.Dialer, v n.PathVersion, h bulkHeader, chunk []byte, epoch uint64, validate func() error) (bulkReceipt, bool, bool, error) {
	c := v.Candidate
	var ack bulkReceipt
	if s.ch == nil {
		ch, e := d.DialPathVersion(ctx, n.Request{Source: c.Source, Target: c.Target, Service: FabricBulkService, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}}, v)
		if e != nil {
			return ack, false, nf.IsPathUnavailable(e), bulkPhase("dial", e)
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
	if e := validate(); e != nil {
		return ack, false, false, e
	}
	if s.chunks >= maxBulkSessionChunks {
		return ack, false, false, nf.ErrCapacity
	}
	if s.heartbeat && (s.heartbeats == 0 || time.Since(s.lastHeartbeat) >= bulkHeartbeatInterval || s.chunks-s.lastHeartbeatChunks >= bulkHeartbeatChunks) {
		if e := s.ping(); e != nil {
			return ack, false, false, e
		}
	}
	if e := s.ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return ack, false, false, bulkPhase("session-frame", e)
	}
	if e := validate(); e != nil {
		return ack, false, false, e
	}
	if _, e := s.ch.Write([]byte{1}); e != nil {
		return ack, false, false, bulkPhase("session-frame", e)
	}
	ack, sent, _, e := exchangeBulkChunk(s.ch, h, chunk, validate)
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
		return bulkPhase("session-finish", e)
	}
	if e := s.ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return bulkPhase("session-finish", e)
	}
	if _, e := s.ch.Write([]byte{0}); e != nil {
		return bulkPhase("session-finish", e)
	}
	var ack [1]byte
	if _, e := io.ReadFull(s.ch, ack[:]); e != nil {
		return bulkPhase("session-finish", e)
	}
	if ack[0] != 0 {
		return bulkPhase("session-finish", n.ErrService)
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
	chunks := 0
	pinged := false
	var lastPing time.Time
	extraPings := 0
	// Legacy op=2 permits one heartbeat per boundary. Explicit idle op=3
	// permits rate-limited consecutive challenges, with a separate budget.
	for i := 0; i < 2*maxBulkSessionChunks+maxIdleHeartbeats+2; i++ {
		if e := life.Err(); e != nil {
			return e
		}
		if !valid() {
			return n.ErrEpoch
		}
		if e := ch.SetDeadline(time.Now().Add(bulkSessionIdle)); e != nil {
			return bulkPhase("session-frame", e)
		}
		var op [1]byte
		if _, e := io.ReadFull(ch, op[:]); e != nil {
			return bulkPhase("session-frame", e)
		}
		if !valid() {
			return n.ErrEpoch
		}
		switch op[0] {
		case 0:
			_, e := ch.Write([]byte{0})
			return bulkPhase("session-finish", e)
		case 1:
			if chunks >= maxBulkSessionChunks {
				return nf.ErrCapacity
			}
			if e := r.Receive(life, s, ch); e != nil {
				return e
			}
			chunks++
			pinged = false
		case 2, 3:
			if chunks >= maxBulkSessionChunks {
				return nf.ErrCapacity
			}
			if pinged {
				if op[0] != 3 || time.Since(lastPing) < idleHeartbeatMinSpacing || extraPings >= maxIdleHeartbeats {
					return nf.ErrCapacity
				}
				extraPings++
			}

			if e := ch.SetDeadline(time.Now().Add(bulkHeartbeatTimeout)); e != nil {
				return e
			}
			var frame [33]byte
			frame[0] = op[0]
			if _, e := io.ReadFull(ch, frame[1:]); e != nil {
				return e
			}
			if !valid() {
				return n.ErrEpoch
			}
			if _, e := ch.Write(frame[:]); e != nil {
				return e
			}
			pinged = true
			lastPing = time.Now()
		default:
			return n.ErrService
		}
	}
	return nf.ErrCapacity
}

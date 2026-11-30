package networkfabric

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

const bulkReuseTimeout = 5 * time.Second
const bulkStreamData byte = 0
const bulkStreamHealth byte = 1
const bulkStreamSharedIdle byte = 2

// Combined-protocol idle maintenance is bounded per task and per connection.
const bulkSharedIdleInterval = 8 * time.Second
const maxQUICSharedIdleLifetime = 192

var ErrBulkReuseHealth = errors.New("fabric_quic_reuse_health_failed")

type bulkHealthCounters struct {
	success atomic.Uint64
	failed  atomic.Uint64
	legacy  atomic.Uint64
	micros  atomic.Uint64
}
type QUICReuseHealthState struct {
	Confirmed         uint64 `json:"confirmed"`
	Failed            uint64 `json:"failed"`
	LegacyConnections uint64 `json:"legacyConnections"`
	ChallengeMicros   uint64 `json:"challengeMicros"`
}

func (m *Manager) quicReuseHealth() QUICReuseHealthState {
	return QUICReuseHealthState{m.bulkHealth.success.Load(), m.bulkHealth.failed.Load(), m.bulkHealth.legacy.Load(), m.bulkHealth.micros.Load()}
}
func supportsBulkHealth(conn *quic.Conn) bool {
	return conn.ConnectionState().TLS.NegotiatedProtocol == bulkMuxHealthALPN || supportsBulkSharedIdle(conn) || supportsBulkIdle(conn)
}
func supportsBulkSharedIdle(conn *quic.Conn) bool {
	return conn.ConnectionState().TLS.NegotiatedProtocol == bulkMuxSharedIdleALPN
}

// Reserved stream IDs for the next task: business budget, plus idle and reuse
// control streams when the combined protocol is negotiated. Stream IDs are
// charged as soon as they are opened, so the reservation is derived from the
// negotiated ALPN rather than from a caller-provided flag.
func bulkStreamReserve(conn *quic.Conn) int {
	reserve := bulkCacheReserveStreams + 1
	if supportsBulkSharedIdle(conn) {
		reserve += maxQUICIdleChallenges
	}
	return reserve
}

// bulkEntryAdmissible is the shared cache/admission rule. Combined-protocol
// connections must also retain at least one more task's idle budget.
func bulkEntryAdmissible(e *bulkMuxEntry) bool {
	if e == nil || e.conn == nil {
		return false
	}
	if e.streams > maxBulkMuxStreams-bulkStreamReserve(e.conn) {
		return false
	}
	return !supportsBulkSharedIdle(e.conn) || maxQUICSharedIdleLifetime-e.idleLifetime >= maxQUICIdleChallenges
}
func writeBulkStreamKind(ctx context.Context, stream *quic.Stream, kind byte) error {
	end := time.Now().Add(bulkReuseTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if e := stream.SetWriteDeadline(end); e != nil {
		return e
	}
	n, e := stream.Write([]byte{kind})
	if e != nil {
		return e
	}
	if n != 1 {
		return io.ErrShortWrite
	}
	return nil
}

// The cache has already transferred exclusive ownership to the task.
// No background goroutine, fallback, or application replay. Control streams
// are counted against the same connection stream budget as business streams.
func (m *Manager) checkBulkReuse(ctx context.Context, c network.Candidate, entry *bulkMuxEntry) (err error) {
	start := time.Now()
	defer func() {
		if err != nil {
			m.bulkHealth.failed.Add(1)
			err = fmt.Errorf("%w: %w", ErrBulkReuseHealth, err)
		} else {
			m.bulkHealth.success.Add(1)
			m.bulkHealth.micros.Add(uint64(time.Since(start).Microseconds()))
		}
	}()
	return m.bulkChallenge(ctx, c, entry, bulkStreamHealth)
}

func (m *Manager) bulkChallenge(ctx context.Context, c network.Candidate, entry *bulkMuxEntry, kind byte) error {
	life, cancel := context.WithTimeout(ctx, bulkReuseTimeout)
	defer cancel()
	stream, e := entry.conn.OpenStreamSync(life)
	if e != nil {
		return e
	}
	entry.streams++
	raw := &muxStreamConn{Stream: stream, conn: entry.conn}
	defer raw.Close()
	stop := context.AfterFunc(life, func() { raw.Close() })
	defer stop()
	if e = writeBulkStreamKind(life, stream, kind); e != nil {
		return e
	}
	ch, e := m.Dial(life, raw, c.Target, c.Service)
	if e != nil {
		return e
	}
	defer ch.Close()
	if ch.Epoch() != entry.epoch {
		return network.ErrEpoch
	}
	end, _ := life.Deadline()
	if e = ch.SetDeadline(end); e != nil {
		return e
	}
	var challenge, reply [32]byte
	if _, e = rand.Read(challenge[:]); e != nil {
		return e
	}
	if n, e := ch.Write(challenge[:]); e != nil {
		return e
	} else if n != len(challenge) {
		return io.ErrShortWrite
	}
	if _, e = io.ReadFull(ch, reply[:]); e != nil {
		return e
	}
	if !bytes.Equal(challenge[:], reply[:]) {
		return network.ErrEvidence
	}
	if e = life.Err(); e != nil {
		return e
	}
	current, e := m.authorize(life, c.Target, c.Service)
	if e != nil {
		return e
	}
	if current.Epoch != entry.epoch {
		return network.ErrEpoch
	}
	select {
	case <-ch.Done():
		return network.ErrTrust
	default:
	}
	return nil
}
func serveBulkHealthChallenge(ctx context.Context, ch *Channel) error {
	end := time.Now().Add(bulkReuseTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if e := ch.SetDeadline(end); e != nil {
		return e
	}
	var challenge [32]byte
	if _, e := io.ReadFull(ch, challenge[:]); e != nil {
		return e
	}
	if n, e := ch.Write(challenge[:]); e != nil {
		return e
	} else if n != len(challenge) {
		return io.ErrShortWrite
	}
	return nil
}

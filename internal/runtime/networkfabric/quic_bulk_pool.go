package networkfabric

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

// One active business stream per lane. Shared mode may borrow a healthy
// idle connection only on the first dial of an explicitly confirmed task.
// No automatic reconnect or application replay within a task.
const maxBulkMuxStreams = 4096

type bulkMuxEntry struct {
	conn           *quic.Conn
	epoch          uint64
	version        network.PathVersion
	active         bool
	streams        int
	idleChallenges int
	idleLifetime   int
	created        time.Time
}
type QUICBulkPool struct {
	manager              *Manager
	mu                   sync.Mutex
	closed               bool
	busy                 map[network.Candidate]bool
	operations           sync.WaitGroup
	life                 context.Context
	cancel               context.CancelFunc
	finished             chan struct{}
	entries              map[network.Candidate]*bulkMuxEntry
	connections, streams int
	reused               int
	cache                *QUICBulkCache
}

func NewQUICBulkPool(m *Manager) *QUICBulkPool {
	life, cancel := context.WithCancel(context.Background())
	return &QUICBulkPool{manager: m, entries: map[network.Candidate]*bulkMuxEntry{}, busy: make(map[network.Candidate]bool), life: life, cancel: cancel, finished: make(chan struct{})}
}
func NewSharedQUICBulkPool(m *Manager, cache *QUICBulkCache) *QUICBulkPool {
	p := NewQUICBulkPool(m)
	p.cache = cache
	return p
}
func (p *QUICBulkPool) Reused() int { p.mu.Lock(); defer p.mu.Unlock(); return p.reused }

// Finish returns only successful, idle, explicitly shared connections.
// Failure or cancellation always discards the operation's connections.
func (p *QUICBulkPool) Finish(success bool) {
	p.mu.Lock()
	if p.closed {
		done := p.finished
		p.mu.Unlock()
		<-done
		return
	}
	p.closed = true
	if len(p.busy) > 0 {
		success = false
	}
	p.cancel()
	p.mu.Unlock()
	p.operations.Wait()
	p.mu.Lock()
	entries := p.entries
	p.entries = nil
	// Only idle entries transfer ownership. Active entries may still
	// have a stream release callback, so inspect active under the mutex.
	reusable := make(map[network.Candidate]bool, len(entries))
	for c, e := range entries {
		reusable[c] = success && p.cache != nil && c.Transport == "quic-mux-shared" && !e.active && supportsBulkHealth(e.conn) && bulkEntryAdmissible(e)
	}
	p.mu.Unlock()
	defer close(p.finished)
	for c, e := range entries {
		if reusable[c] {
			p.cache.put(c, e)
		} else {
			_ = e.conn.CloseWithError(0, "")
		}
	}
}

func (p *QUICBulkPool) Stats() (connections, streams int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connections, p.streams
}
func (p *QUICBulkPool) Close() { p.Finish(false) }

type muxStreamConn struct {
	*quic.Stream
	conn    *quic.Conn
	once    sync.Once
	release func()
}

func (c *muxStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *muxStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
func (c *muxStreamConn) CloseWrite() error    { return c.Stream.Close() }
func (c *muxStreamConn) Close() error {
	c.once.Do(func() {
		// Closing a stream must interrupt both directions without closing the
		// outer connection. The peer waits for this signal after its receipt.
		c.CancelRead(0)
		c.CancelWrite(0)
		if c.release != nil {
			c.release()
		}
	})
	return nil
}

var _ net.Conn = (*muxStreamConn)(nil)

// Shared connections may only be obtained through the version-aware Dialer.
func (p *QUICBulkPool) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	if c.Transport == "quic-mux-shared" {
		return nil, network.Observation{}, network.ErrPath
	}
	return p.dialVersion(ctx, network.PathVersion{Candidate: c})
}
func (p *QUICBulkPool) dialVersion(ctx context.Context, v network.PathVersion) (net.Conn, network.Observation, error) {
	c := v.Candidate
	if c.Transport == "quic-mux-shared" && v.Revision == 0 {
		return nil, network.Observation{}, network.ErrPath
	}
	var none network.Observation
	if p.manager == nil || c.Source != p.manager.NodeID() || c.Service != ClipboardBulkService || (c.Transport != "quic-mux" && c.Transport != "quic-mux-idle" && !(c.Transport == "quic-mux-shared" && p.cache != nil)) || c.Mode != network.QUICEndpoint {
		return nil, none, network.ErrPathMode
	}
	a, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil || a.Port() == 0 || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().IsLinkLocalUnicast() || a.Addr().Zone() != "" || network.IsFakeIP(a.Addr()) {
		return nil, none, network.ErrPath
	}
	ctx, stop := p.laneContext(ctx)
	defer stop()
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	entry, release, e := p.reserveLane(c, false)
	if e != nil {
		return nil, none, e
	}
	defer release()
	trust, e := p.manager.authorize(deadline, c.Target, c.Service)
	if e != nil {
		return nil, none, e
	}
	if entry == nil {
		if c.Transport == "quic-mux-shared" {
			entry = p.cache.take(deadline, v, trust.Epoch)
			if err := deadline.Err(); err != nil {
				if entry != nil {
					_ = entry.conn.CloseWithError(0, "")
				}
				return nil, none, err
			}
			if entry != nil {
				// Reserve business, idle-control and reuse-control streams for
				// the next maximum task before accepting exclusive handoff.
				if !supportsBulkHealth(entry.conn) || !bulkEntryAdmissible(entry) {
					_ = entry.conn.CloseWithError(0, "")
					entry = nil
				} else {
					if e := p.manager.checkBulkReuse(deadline, c, entry); e != nil {
						_ = entry.conn.CloseWithError(0, "")
						return nil, none, e
					}
					// Idle challenge accounting is per task and restarts on a
					// successful borrow. The lifetime counter is separate.
					entry.idleChallenges = 0
					p.mu.Lock()
					p.reused++
					p.mu.Unlock()
				}
			}
		}
		if entry == nil {
			cfg := p.manager.quicTLSConfig(deadline, c.Target, false, c.Service, true)
			if c.Transport == "quic-mux-shared" {
				cfg = p.manager.quicTLSBulkShared(deadline, c.Target)
			} else if c.Transport == "quic-mux-idle" {
				cfg.NextProtos = []string{bulkMuxIdleALPN}
			}
			conn, e := p.manager.dialQUICService(deadline, a, c.Service, cfg, quicServiceConfig(c.Service))
			if e != nil {
				return nil, none, classifyQUICDial(ctx, e)
			}
			entry = &bulkMuxEntry{conn: conn, epoch: trust.Epoch, version: v, created: time.Now()}
			p.mu.Lock()
			p.connections++
			p.mu.Unlock()
			if c.Transport == "quic-mux-shared" && !supportsBulkHealth(conn) {
				p.manager.bulkHealth.legacy.Add(1)
			}

		}
		p.mu.Lock()
		p.entries[c] = entry
		p.mu.Unlock()
	}
	if entry.version != v {
		return nil, none, network.ErrPath
	}
	if entry.epoch != trust.Epoch {
		return nil, none, network.ErrEpoch
	}
	if entry.active || entry.streams >= maxBulkMuxStreams {
		return nil, none, ErrCapacity
	}
	if entry.conn.Context().Err() != nil {
		return nil, none, net.ErrClosed
	}
	if entry.conn.RemoteAddr().String() != a.String() {
		return nil, none, network.ErrEvidence
	}
	stream, e := entry.conn.OpenStreamSync(deadline)
	if e != nil {
		return nil, none, e
	}
	// OpenStreamSync consumes a stream ID even if the protocol tag fails.
	// Charge the connection budget now, separately from business statistics.
	entry.streams++
	if supportsBulkHealth(entry.conn) {
		if e = writeBulkStreamKind(deadline, stream, bulkStreamData); e != nil {
			stream.CancelRead(0)
			stream.CancelWrite(0)
			// A partial tag is a protocol failure, never cache or reuse this
			// outer connection. Keep the closed entry until task Finish so
			// no subsequent Dial can reopen the lane within this task.
			_ = entry.conn.CloseWithError(0, "")
			return nil, none, e
		}
	}
	p.mu.Lock()
	if p.closed || deadline.Err() != nil {
		p.mu.Unlock()
		stream.CancelRead(0)
		stream.CancelWrite(0)
		_ = entry.conn.CloseWithError(0, "")
		if err := deadline.Err(); err != nil {
			return nil, none, err
		}
		return nil, none, net.ErrClosed
	}
	entry.active = true
	p.streams++
	p.mu.Unlock()
	raw := &muxStreamConn{Stream: stream, conn: entry.conn, release: func() { p.mu.Lock(); entry.active = false; p.mu.Unlock() }}
	now := time.Now()
	return raw, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "authenticated QUIC bulk multiplexed UDP stream"}, nil
}

func (m *Manager) serveBulkMux(ctx context.Context, conn *quic.Conn, handle func(context.Context, *Channel) error) {
	ctx, cancelLife := context.WithTimeout(ctx, 30*time.Minute)
	defer cancelLife()
	stop := context.AfterFunc(ctx, func() { _ = conn.CloseWithError(0, "") })
	defer stop()
	certs := conn.ConnectionState().TLS.PeerCertificates
	if len(certs) != 1 {
		return
	}
	key, ok := certs[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return
	}
	peer, e := network.DeriveNodeID(key)
	if e != nil {
		return
	}
	trust, e := m.authorize(ctx, peer, ClipboardBulkService)
	if e != nil || !key.Equal(trust.Key) {
		return
	}
	epoch := trust.Epoch
	previousHealth := false
	idleCount := 0
	var lastIdle time.Time
	sharedIdleCount := 0
	var lastSharedIdle time.Time
	for i := 0; i < maxBulkMuxStreams; i++ {
		// Recheck the pinned outer trust while idle, not only after the next
		// stream arrives. A revoked peer must not hold an idle worker slot.
		until := time.Now().Add(30 * time.Second)
		var stream *quic.Stream
		for {
			idle, cancel := context.WithDeadline(ctx, earlierBulkDeadline(until, time.Now().Add(time.Second)))
			stream, e = conn.AcceptStream(idle)
			cancel()
			if e == nil {
				break
			}
			if !errors.Is(e, context.DeadlineExceeded) || ctx.Err() != nil || conn.Context().Err() != nil || !time.Now().Before(until) {
				return
			}
			current, err := m.authorize(ctx, peer, ClipboardBulkService)
			if err != nil || current.Epoch != epoch || !key.Equal(current.Key) {
				return
			}
		}
		current, e := m.authorize(ctx, peer, ClipboardBulkService)
		if e != nil || current.Epoch != epoch || !key.Equal(current.Key) {
			return
		}
		kind := bulkStreamData
		if supportsBulkHealth(conn) {
			if e := stream.SetReadDeadline(time.Now().Add(bulkReuseTimeout)); e != nil {
				return
			}
			var tag [1]byte
			if _, e := io.ReadFull(stream, tag[:]); e != nil {
				return
			}
			kind = tag[0]
			switch kind {
			case bulkStreamData:
			case bulkStreamHealth:
				if i == 0 {
					return
				}
				if supportsBulkSharedIdle(conn) {
					// At most one reuse challenge between business streams. Idle
					// controls are tracked separately and never reset this flag.
					if previousHealth {
						return
					}
				} else if supportsBulkIdle(conn) {
					if idleCount >= maxQUICIdleChallenges || (previousHealth && time.Since(lastIdle) < 8*time.Second) {
						return
					}
					idleCount++
					lastIdle = time.Now()
				} else if previousHealth {
					return
				}
			case bulkStreamSharedIdle:
				// Only the combined protocol may carry idle controls, and never
				// before the first business stream.
				if !supportsBulkSharedIdle(conn) || i == 0 {
					return
				}
				now := time.Now()
				if sharedIdleCount >= maxQUICSharedIdleLifetime || (!lastSharedIdle.IsZero() && now.Sub(lastSharedIdle) < bulkSharedIdleInterval) {
					return
				}
				sharedIdleCount++
				lastSharedIdle = now
			default:
				return
			}
		}
		selected := handle
		if kind == bulkStreamHealth || kind == bulkStreamSharedIdle {
			selected = serveBulkHealthChallenge
		}
		if !m.serveBulkMuxStream(ctx, conn, stream, peer, epoch, selected) {
			return
		}
		// Idle controls do not change the reuse flag, so an immediate borrow is
		// legal after a task-local idle challenge.
		if kind != bulkStreamSharedIdle {
			previousHealth = kind == bulkStreamHealth
		}
	}
}
func (m *Manager) serveBulkMuxStream(ctx context.Context, conn *quic.Conn, stream *quic.Stream, peer network.NodeID, epoch uint64, handle func(context.Context, *Channel) error) bool {
	raw := &muxStreamConn{Stream: stream, conn: conn}
	defer raw.Close()
	attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
	ch, e := m.Accept(attempt, raw, ClipboardBulkService)
	cancel()
	if e != nil {
		return false
	}
	defer ch.Close()
	if ch.Peer() != peer || ch.Epoch() != epoch {
		return false
	}
	life, finish := context.WithTimeout(ctx, 120*time.Second)
	defer finish()
	if e = handle(life, ch); e != nil {
		return false
	}
	// The sender has to consume the authenticated receipt before closing.
	// A timeout or unexpected trailing application byte terminates the pool.
	if e = ch.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
		return false
	}
	var unused [1]byte
	n, e := ch.Read(unused[:])
	if n != 0 || e == nil {
		return false
	}
	var reset *quic.StreamError
	if !errors.Is(e, io.EOF) && (!errors.As(e, &reset) || !reset.Remote || reset.ErrorCode != 0 || reset.StreamID != stream.StreamID()) {
		return false
	}
	select {
	case <-ch.Done():
		return false
	default:
	}
	return conn.Context().Err() == nil
}

func earlierBulkDeadline(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

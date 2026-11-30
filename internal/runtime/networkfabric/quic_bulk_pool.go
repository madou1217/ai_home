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

// A mux connection is scoped to one explicit candidate and one send operation.
// It has one active business stream at a time per lane; no background dialing,
// cross-job reuse, automatic reconnect, or replay.
const maxBulkMuxStreams = 4096

type bulkMuxEntry struct {
	conn    *quic.Conn
	epoch   uint64
	active  bool
	streams int
}
type QUICBulkPool struct {
	manager              *Manager
	mu                   sync.Mutex
	closed               bool
	entries              map[network.Candidate]*bulkMuxEntry
	connections, streams int
}

func NewQUICBulkPool(m *Manager) *QUICBulkPool {
	return &QUICBulkPool{manager: m, entries: map[network.Candidate]*bulkMuxEntry{}}
}
func (p *QUICBulkPool) Stats() (connections, streams int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connections, p.streams
}
func (p *QUICBulkPool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	for _, e := range p.entries {
		_ = e.conn.CloseWithError(0, "")
	}
	clear(p.entries)
}

type muxStreamConn struct {
	*quic.Stream
	conn    *quic.Conn
	once    sync.Once
	release func()
}

func (c *muxStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *muxStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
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

func (p *QUICBulkPool) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if p.manager == nil || c.Source != p.manager.NodeID() || c.Service != ClipboardBulkService || c.Transport != "quic-mux" || c.Mode != network.QUICEndpoint {
		return nil, none, network.ErrPathMode
	}
	a, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil || a.Port() == 0 || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().IsLinkLocalUnicast() || a.Addr().Zone() != "" {
		return nil, none, network.ErrPath
	}
	trust, e := p.manager.authorize(ctx, c.Target, c.Service)
	if e != nil {
		return nil, none, e
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, none, net.ErrClosed
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	entry := p.entries[c]
	if entry == nil {
		if len(p.entries) >= 2 {
			return nil, none, ErrCapacity
		}
		conn, e := quic.DialAddr(deadline, a.String(), p.manager.quicTLSConfig(deadline, c.Target, false, c.Service, true), quicServiceConfig(c.Service))
		if e != nil {
			return nil, none, classifyQUICDial(ctx, e)
		}
		entry = &bulkMuxEntry{conn: conn, epoch: trust.Epoch}
		p.entries[c] = entry
		p.connections++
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
	entry.active = true
	entry.streams++
	p.streams++
	raw := &muxStreamConn{Stream: stream, conn: entry.conn, release: func() { p.mu.Lock(); entry.active = false; p.mu.Unlock() }}
	now := time.Now()
	return raw, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "authenticated QUIC bulk multiplexed UDP stream"}, nil
}

func (m *Manager) serveBulkMux(ctx context.Context, conn *quic.Conn, handle func(context.Context, *Channel) error) {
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
	for i := 0; i < maxBulkMuxStreams; i++ {
		idle, cancel := context.WithTimeout(ctx, 30*time.Second)
		stream, e := conn.AcceptStream(idle)
		cancel()
		if e != nil {
			return
		}
		current, e := m.authorize(ctx, peer, ClipboardBulkService)
		if e != nil || current.Epoch != epoch || !key.Equal(current.Key) {
			return
		}
		if !m.serveBulkMuxStream(ctx, conn, stream, peer, epoch, handle) {
			return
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

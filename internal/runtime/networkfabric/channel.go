package networkfabric

import (
	"crypto/tls"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// Channel exposes only authenticated TLS I/O. Closing the raw transport
// immediately interrupts local blocked operations during trust revocation.
type Channel struct {
	manager      *Manager
	tls          *tls.Conn
	raw          net.Conn
	peer         network.NodeID
	service      network.ServiceID
	epoch        uint64
	closed       atomic.Bool
	done         chan struct{}
	sequence     uint64
	incoming     bool
	readyAt      time.Time // published under the manager registration lock
	ready        atomic.Bool
	readBytes    atomic.Uint64
	writtenBytes atomic.Uint64
	lastRead     atomic.Int64
	lastWrite    atomic.Int64

	pathMu         sync.RWMutex
	pathID         network.PathID
	mode           network.Mode
	transport      string
	evidenceSource string

	clipboardExchangeUsed atomic.Bool
}

func (c *Channel) Peer() network.NodeID       { return c.peer }
func (c *Channel) Service() network.ServiceID { return c.service }
func (c *Channel) PathID() network.PathID {
	c.pathMu.RLock()
	defer c.pathMu.RUnlock()
	return c.pathID
}
func (c *Channel) Mode() network.Mode {
	c.pathMu.RLock()
	defer c.pathMu.RUnlock()
	return c.mode
}
func (c *Channel) Transport() string {
	c.pathMu.RLock()
	defer c.pathMu.RUnlock()
	return c.transport
}
func (c *Channel) EvidenceSource() string {
	c.pathMu.RLock()
	defer c.pathMu.RUnlock()
	return c.evidenceSource
}
func (c *Channel) setPathMetadata(pathID network.PathID, mode network.Mode, transport, evidenceSource string) {
	c.pathMu.Lock()
	c.pathID = pathID
	c.mode = mode
	c.transport = transport
	c.evidenceSource = evidenceSource
	c.pathMu.Unlock()
}
func (c *Channel) pathMetadata() (network.PathID, network.Mode, string, string) {
	c.pathMu.RLock()
	defer c.pathMu.RUnlock()
	return c.pathID, c.mode, c.transport, c.evidenceSource
}

// Done is closed when this authenticated local channel is invalidated.
func (c *Channel) Done() <-chan struct{} { return c.done }
func (c *Channel) Epoch() uint64         { return c.epoch }
func (c *Channel) Read(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	n, err := c.tls.Read(b)
	if n > 0 && c.ready.Load() {
		c.readBytes.Add(uint64(n))
		recordActivity(&c.lastRead)
	}
	return n, err
}
func (c *Channel) Write(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	n, err := c.tls.Write(b)
	if n > 0 && c.ready.Load() {
		c.writtenBytes.Add(uint64(n))
		recordActivity(&c.lastWrite)
	}
	return n, err
}
func (c *Channel) LocalAddr() net.Addr                { return c.tls.LocalAddr() }
func (c *Channel) RemoteAddr() net.Addr               { return c.tls.RemoteAddr() }
func (c *Channel) SetDeadline(t time.Time) error      { return c.tls.SetDeadline(t) }
func (c *Channel) SetReadDeadline(t time.Time) error  { return c.tls.SetReadDeadline(t) }
func (c *Channel) SetWriteDeadline(t time.Time) error { return c.tls.SetWriteDeadline(t) }

// CloseWrite flushes TLS close_notify and gracefully closes the write direction
// of the underlying transport (e.g. TCP FIN or QUIC stream FIN) without
// aborting unread buffered frames via RESET_STREAM.
func (c *Channel) CloseWrite() error {
	if c.closed.Load() {
		return net.ErrClosed
	}
	err := c.tls.CloseWrite()
	if cw, ok := c.raw.(interface{ CloseWrite() error }); ok {
		if cwErr := cw.CloseWrite(); err == nil {
			err = cwErr
		}
	}
	return err
}

// FinishResponse lets the peer consume a final service receipt before the
// owning transport is torn down. Closing a QUIC connection immediately after
// Write can discard its still queued receipt; relay TLS needs the same bounded
// half-close so the coordinator drains the final records before closing both sides.
func (c *Channel) FinishResponse() {
	if c.CloseWrite() != nil {
		return
	}
	if c.SetReadDeadline(time.Now().Add(2*time.Second)) == nil {
		var unused [1]byte
		_, _ = c.Read(unused[:])
	}
}

func (c *Channel) Close() error {
	c.manager.mu.Lock()
	closeRaw := c.manager.detachLocked(c)
	c.manager.mu.Unlock()
	if closeRaw {
		c.manager.closeTransport(c)
	}
	return nil
}

// Preserve the latest observed timestamp even if concurrent I/O calls
// finish in a different order. Wall-clock timestamps are diagnostic only.
func recordActivity(dst *atomic.Int64) {
	now := time.Now().UnixNano()
	for old := dst.Load(); now > old; old = dst.Load() {
		if dst.CompareAndSwap(old, now) {
			return
		}
	}
}

var _ net.Conn = (*Channel)(nil)

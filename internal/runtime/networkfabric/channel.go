package networkfabric

import (
	"crypto/tls"
	"net"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// Channel exposes only authenticated TLS I/O. Closing the raw transport
// immediately interrupts local blocked operations during trust revocation.
type Channel struct {
	manager *Manager
	tls     *tls.Conn
	raw     net.Conn
	peer    network.NodeID
	service network.ServiceID
	epoch   uint64
	closed  atomic.Bool
	done    chan struct{}
}

func (c *Channel) Peer() network.NodeID       { return c.peer }
func (c *Channel) Service() network.ServiceID { return c.service }

// Done is closed when this authenticated local channel is invalidated.
func (c *Channel) Done() <-chan struct{} { return c.done }
func (c *Channel) Epoch() uint64         { return c.epoch }
func (c *Channel) Read(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return c.tls.Read(b)
}
func (c *Channel) Write(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return c.tls.Write(b)
}
func (c *Channel) LocalAddr() net.Addr                { return c.tls.LocalAddr() }
func (c *Channel) RemoteAddr() net.Addr               { return c.tls.RemoteAddr() }
func (c *Channel) SetDeadline(t time.Time) error      { return c.tls.SetDeadline(t) }
func (c *Channel) SetReadDeadline(t time.Time) error  { return c.tls.SetReadDeadline(t) }
func (c *Channel) SetWriteDeadline(t time.Time) error { return c.tls.SetWriteDeadline(t) }
func (c *Channel) Close() error {
	c.manager.mu.Lock()
	closeRaw := c.manager.detachLocked(c)
	c.manager.mu.Unlock()
	if closeRaw {
		c.manager.closeTransport(c)
	}
	return nil
}

var _ net.Conn = (*Channel)(nil)

package networktransport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
)

// SSH resolves only operator-authorized routes, not arbitrary credentials or
// arbitrary SSH commands. Each channel owns its SSH connection. The target is
// a loopback listener on the final SSH host; no remote shell is executed.
type SSH struct {
	Resolve func(context.Context, network.Candidate) (sshremote.Config, error)
}

func strictConfig(c sshremote.Config, depth int) (sshremote.Config, error) {
	if depth > 5 || c.HostKeyCallback != nil {
		return c, network.ErrPath
	}
	c.StrictHostKeyChecking = true
	if c.Jump != nil {
		j, e := strictConfig(*c.Jump, depth+1)
		if e != nil {
			return c, e
		}
		c.Jump = &j
	}
	return c, nil
}
func (s SSH) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if c.Transport != "ssh" || c.Mode != network.SSHForward {
		return nil, none, network.ErrPathMode
	}
	if s.Resolve == nil {
		return nil, none, network.ErrPath
	}
	host, port, e := net.SplitHostPort(c.Endpoint)
	if e != nil {
		return nil, none, network.ErrPath
	}
	ip, e := netip.ParseAddr(host)
	if e != nil || !ip.IsLoopback() {
		return nil, none, network.ErrPath
	}
	n, e := strconv.ParseUint(port, 10, 16)
	if e != nil || n == 0 {
		return nil, none, network.ErrPath
	}
	config, e := s.Resolve(ctx, c)
	if e != nil {
		return nil, none, e
	}
	config, e = strictConfig(config, 0)
	if e != nil {
		return nil, none, e
	}
	client, e := sshremote.Dial(ctx, config, 5*time.Second)
	if e != nil {
		return nil, none, e
	}
	conn, e := client.DialTCP(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.FormatUint(n, 10)))
	if e != nil {
		client.Close()
		return nil, none, e
	}
	now := time.Now()
	// SSH direct-tcpip proves channel establishment through authenticated SSH;
	// it does not prove a direct physical route, independent bandwidth or egress.
	return &ownedSSH{Conn: conn, client: client}, network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: network.SSHForward, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: "authenticated SSH direct-tcpip channel"}, nil
}

// x/crypto SSH channel sockets do not support standard deadlines. A dedicated
// owned channel can enforce a deadline by closing the SSH connection. Expiry
// is irreversible: callers must reconnect instead of reusing a timed-out stream.
type ownedSSH struct {
	net.Conn
	client                *sshremote.Client
	mu                    sync.Mutex
	closed                bool
	readTimer, writeTimer *time.Timer
	readGen, writeGen     uint64
}

func (c *ownedSSH) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.readTimer != nil {
		c.readTimer.Stop()
	}
	if c.writeTimer != nil {
		c.writeTimer.Stop()
	}
	c.mu.Unlock()
	// Close the SSH transport first to interrupt channel I/O.
	return errors.Join(c.client.Close(), c.Conn.Close())
}
func (c *ownedSSH) set(t time.Time, read, write bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	apply := func(timer **time.Timer, gen *uint64) {
		*gen++
		current := *gen
		if *timer != nil {
			(*timer).Stop()
			*timer = nil
		}
		if t.IsZero() {
			return
		}
		*timer = time.AfterFunc(time.Until(t), func() {
			c.mu.Lock()
			if c.closed || *gen != current {
				c.mu.Unlock()
				return
			}
			// Mark closed under the lock so a concurrent deadline reset cannot
			// resurrect a channel whose deadline has already fired.
			c.closed = true
			if c.readTimer != nil {
				c.readTimer.Stop()
			}
			if c.writeTimer != nil {
				c.writeTimer.Stop()
			}
			c.mu.Unlock()
			_ = c.client.Close()
			_ = c.Conn.Close()
		})
	}
	if read {
		apply(&c.readTimer, &c.readGen)
	}
	if write {
		apply(&c.writeTimer, &c.writeGen)
	}
	return nil
}
func (c *ownedSSH) SetDeadline(t time.Time) error      { return c.set(t, true, true) }
func (c *ownedSSH) SetReadDeadline(t time.Time) error  { return c.set(t, true, false) }
func (c *ownedSSH) SetWriteDeadline(t time.Time) error { return c.set(t, false, true) }

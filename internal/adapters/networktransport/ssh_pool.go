package networktransport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
)

const defaultSSHPoolIdleTimeout = 5 * time.Minute

// SSHPool multiplexes Fabric SSH-fallback streams (direct-tcpip) over one
// authenticated *sshremote.Client per target SSH configuration, enforcing
// strict host-key verification on every hop.
type SSHPool struct {
	Resolve     func(context.Context, network.Candidate) (sshremote.Config, error)
	DialTimeout time.Duration
	IdleTimeout time.Duration

	mu      sync.Mutex
	closed  bool
	entries map[string]*sshPoolEntry
}

type sshPoolEntry struct {
	client   *sshremote.Client
	lastUsed time.Time
	active   int
}

// NewSSHPool creates a pooled reusable SSH transport adapter.
func NewSSHPool(resolve func(context.Context, network.Candidate) (sshremote.Config, error)) *SSHPool {
	return &SSHPool{
		Resolve:     resolve,
		DialTimeout: 5 * time.Second,
		IdleTimeout: defaultSSHPoolIdleTimeout,
		entries:     make(map[string]*sshPoolEntry),
	}
}

// Dial opens a direct-tcpip stream over a pooled authenticated SSH connection.
// If a cached SSH client fails to open a channel, it is evicted and re-dialed once.
func (p *SSHPool) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if p == nil || p.Resolve == nil {
		return nil, none, network.ErrPath
	}
	if (c.Transport != "ssh" && c.Transport != "ssh-pool") || c.Mode != network.SSHForward {
		return nil, none, network.ErrPathMode
	}
	host, port, err := net.SplitHostPort(c.Endpoint)
	if err != nil {
		return nil, none, network.ErrPath
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return nil, none, network.ErrPath
	}
	portNum, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNum == 0 {
		return nil, none, network.ErrPath
	}
	cfg, err := p.Resolve(ctx, c)
	if err != nil {
		return nil, none, err
	}
	cfg, err = strictConfig(cfg, 0)
	if err != nil {
		return nil, none, err
	}
	key := sshPoolKey(cfg, 0)
	target := net.JoinHostPort(ip.String(), strconv.FormatUint(portNum, 10))

	entry, reused, err := p.acquire(ctx, key, cfg)
	if err != nil {
		return nil, none, err
	}
	conn, err := entry.client.DialTCP(ctx, "tcp", target)
	if err != nil && reused {
		p.evict(key, entry)
		entry, _, err = p.acquire(ctx, key, cfg)
		if err != nil {
			return nil, none, err
		}
		conn, err = entry.client.DialTCP(ctx, "tcp", target)
	}
	if err != nil {
		p.releaseStream(key, entry, true)
		return nil, none, err
	}
	now := time.Now()
	wrapped := &pooledSSHConn{
		Conn: conn,
		onClose: func() {
			p.releaseStream(key, entry, false)
		},
	}
	obs := network.Observation{
		Source:         c.Source,
		Target:         c.Target,
		Service:        c.Service,
		Path:           c.ID,
		Mode:           network.SSHForward,
		Observed:       true,
		ObservedAt:     now,
		ExpiresAt:      now.Add(30 * time.Second),
		EvidenceSource: "pooled authenticated SSH direct-tcpip channel",
	}
	return wrapped, obs, nil
}

// Close terminates all pooled SSH connections and prevents further dials.
func (p *SSHPool) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	entries := p.entries
	p.entries = nil
	p.mu.Unlock()
	var errs []error
	for _, entry := range entries {
		if entry != nil && entry.client != nil {
			errs = append(errs, entry.client.Close())
		}
	}
	return errors.Join(errs...)
}

func (p *SSHPool) acquire(ctx context.Context, key string, cfg sshremote.Config) (*sshPoolEntry, bool, error) {
	idleLimit := p.IdleTimeout
	if idleLimit <= 0 {
		idleLimit = defaultSSHPoolIdleTimeout
	}
	now := time.Now()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false, net.ErrClosed
	}
	if p.entries == nil {
		p.entries = make(map[string]*sshPoolEntry)
	}
	var stale []*sshremote.Client
	for k, e := range p.entries {
		if e.active == 0 && now.Sub(e.lastUsed) > idleLimit {
			stale = append(stale, e.client)
			delete(p.entries, k)
		}
	}
	if existing, ok := p.entries[key]; ok {
		existing.active++
		existing.lastUsed = now
		p.mu.Unlock()
		for _, c := range stale {
			_ = c.Close()
		}
		return existing, true, nil
	}
	p.mu.Unlock()
	for _, c := range stale {
		_ = c.Close()
	}

	timeout := p.DialTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	client, err := sshremote.Dial(ctx, cfg, timeout)
	if err != nil {
		return nil, false, err
	}
	entry := &sshPoolEntry{client: client, lastUsed: time.Now(), active: 1}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		return nil, false, net.ErrClosed
	}
	if existing, ok := p.entries[key]; ok {
		existing.active++
		existing.lastUsed = time.Now()
		p.mu.Unlock()
		_ = client.Close()
		return existing, true, nil
	}
	p.entries[key] = entry
	p.mu.Unlock()
	return entry, false, nil
}

func (p *SSHPool) evict(key string, entry *sshPoolEntry) {
	p.mu.Lock()
	if entry.active > 0 {
		entry.active--
	}
	shouldClose := false
	if p.entries != nil && p.entries[key] == entry {
		delete(p.entries, key)
		shouldClose = true
	}
	p.mu.Unlock()
	if shouldClose && entry.client != nil {
		_ = entry.client.Close()
	}
}

func (p *SSHPool) releaseStream(key string, entry *sshPoolEntry, evictOnError bool) {
	p.mu.Lock()
	if entry.active > 0 {
		entry.active--
	}
	entry.lastUsed = time.Now()
	shouldClose := false
	if evictOnError && p.entries != nil && p.entries[key] == entry {
		delete(p.entries, key)
		shouldClose = true
	}
	p.mu.Unlock()
	if shouldClose && entry.client != nil {
		_ = entry.client.Close()
	}
}

func sshPoolKey(cfg sshremote.Config, depth int) string {
	h := sha256.New()
	var writeCfg func(c sshremote.Config, d int)
	writeCfg = func(c sshremote.Config, d int) {
		fmt.Fprintf(h, "d=%d|h=%s|p=%d|u=%s|a=%s|id=%s|kh=%s|hd=%s|strict=%v|alg=%s\x00",
			d, strings.ToLower(strings.TrimSpace(c.Host)), c.Port, c.User, c.AuthType,
			c.IdentityFile, c.KnownHostsPath, c.HomeDir, c.StrictHostKeyChecking, strings.Join(c.HostKeyAlgorithms, ","))
		// Include hashed credential material so distinct keys/passwords never collide.
		cred := sha256.Sum256([]byte(c.Password + "\x00" + c.PrivateKey + "\x00" + c.Passphrase))
		h.Write(cred[:])
		if c.Jump != nil && d < 5 {
			writeCfg(*c.Jump, d+1)
		}
	}
	writeCfg(cfg, depth)
	return hex.EncodeToString(h.Sum(nil))
}

// pooledSSHConn enforces stream-level deadlines without closing the shared SSH client.
type pooledSSHConn struct {
	net.Conn
	onClose               func()
	mu                    sync.Mutex
	closed                bool
	readTimer, writeTimer *time.Timer
	readGen, writeGen     uint64
}

func (c *pooledSSHConn) Close() error {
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
	err := c.Conn.Close()
	if c.onClose != nil {
		c.onClose()
	}
	return err
}

func (c *pooledSSHConn) set(t time.Time, read, write bool) error {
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
			c.closed = true
			if c.readTimer != nil {
				c.readTimer.Stop()
			}
			if c.writeTimer != nil {
				c.writeTimer.Stop()
			}
			c.mu.Unlock()
			_ = c.Conn.Close()
			if c.onClose != nil {
				c.onClose()
			}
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

func (c *pooledSSHConn) SetDeadline(t time.Time) error      { return c.set(t, true, true) }
func (c *pooledSSHConn) SetReadDeadline(t time.Time) error  { return c.set(t, true, false) }
func (c *pooledSSHConn) SetWriteDeadline(t time.Time) error { return c.set(t, false, true) }

var _ net.Conn = (*pooledSSHConn)(nil)

package networkfabric

import (
	"context"
	"github.com/madou1217/ai_home/core/network"
	"sync"
	"time"
)

// A single idle connection cache per runtime, never a background dialer.
// A cache entry is exclusively owned by either the cache or an active pool.
// Idle expiry is shorter than the receiving mux's 30s stream wait.
const bulkCacheIdle = 20 * time.Second
const bulkCacheMaxAge = 10 * time.Minute
const bulkCacheReserveStreams = 2049

type QUICBulkCache struct {
	mu        sync.Mutex
	manager   *Manager
	registry  *Registry
	closed    bool
	candidate network.Candidate
	entry     *bulkMuxEntry
	idleSince time.Time
}
type QUICBulkCacheState struct {
	IdleConnections    int `json:"idleConnections"`
	IdleTimeoutSeconds int `json:"idleTimeoutSeconds"`
	MaxReuseAgeSeconds int `json:"maxReuseAgeSeconds"`
}

func NewQUICBulkCache(m *Manager, r *Registry) *QUICBulkCache {
	return &QUICBulkCache{manager: m, registry: r}
}
func (c *QUICBulkCache) State() QUICBulkCacheState {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	if c.entry != nil {
		n = 1
	}
	return QUICBulkCacheState{n, int(bulkCacheIdle.Seconds()), int(bulkCacheMaxAge.Seconds())}
}
func (c *QUICBulkCache) dropLocked() {
	if c.entry != nil {
		_ = c.entry.conn.CloseWithError(0, "")
		c.entry = nil
	}
}
func (c *QUICBulkCache) validLocked(ctx context.Context) bool {
	e := c.entry
	if e == nil || e.active || e.conn.Context().Err() != nil || time.Since(c.idleSince) >= bulkCacheIdle || time.Since(e.created) >= bulkCacheMaxAge || e.streams > maxBulkMuxStreams-bulkCacheReserveStreams {
		return false
	}
	current, err := c.registry.Get(c.candidate.ID)
	if err != nil || current != c.candidate {
		return false
	}
	trust, err := c.manager.authorize(ctx, c.candidate.Target, c.candidate.Service)
	return err == nil && trust.Epoch == e.epoch && e.conn.RemoteAddr().String() == c.candidate.Endpoint
}
func (c *QUICBulkCache) take(candidate network.Candidate, epoch uint64) *bulkMuxEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if c.candidate != candidate || !c.validLocked(ctx) || c.entry.epoch != epoch {
		c.dropLocked()
		return nil
	}
	e := c.entry
	c.entry = nil
	return e
}
func (c *QUICBulkCache) put(candidate network.Candidate, e *bulkMuxEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = e.conn.CloseWithError(0, "")
		return
	}
	c.dropLocked()
	c.entry = e
	c.candidate = candidate
	c.idleSince = time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !c.validLocked(ctx) {
		c.dropLocked()
	}
}

// Run performs only passive expiry, path and trust checks; no traffic is
// originated except the QUIC transport's existing authenticated keepalive.
func (c *QUICBulkCache) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	defer c.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.mu.Lock()
			if c.entry != nil && !c.validLocked(ctx) {
				c.dropLocked()
			}
			c.mu.Unlock()
		}
	}
}
func (c *QUICBulkCache) Close() { c.mu.Lock(); defer c.mu.Unlock(); c.closed = true; c.dropLocked() }

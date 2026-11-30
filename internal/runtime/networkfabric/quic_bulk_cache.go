package networkfabric

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// A bounded cache of exclusively owned idle connections. No background
// dialing, shared mutable streams, or concurrent task admission.
const bulkCacheIdle = 20 * time.Second
const bulkCacheMaxAge = 10 * time.Minute
const bulkCacheReserveStreams = 2049
const bulkCacheCapacity = 2

type cachedBulkMux struct {
	entry     *bulkMuxEntry
	idleSince time.Time
	order     uint64
}
type QUICBulkCache struct {
	mu                                     sync.Mutex
	manager                                *Manager
	registry                               *Registry
	closed                                 bool
	entries                                map[network.Candidate]cachedBulkMux
	sequence                               uint64
	hits, misses, evictions, invalidations uint64
}
type QUICBulkIdlePath struct {
	Path        network.PathID `json:"pathId"`
	Target      network.NodeID `json:"nodeId"`
	Endpoint    string         `json:"endpoint"`
	Epoch       uint64         `json:"epoch"`
	IdleSince   time.Time      `json:"idleSince"`
	ExpiresAt   time.Time      `json:"expiresAt"`
	StreamsUsed int            `json:"streamsUsed"`
}
type QUICBulkCacheState struct {
	IdleConnections    int                `json:"idleConnections"`
	Capacity           int                `json:"capacity"`
	IdleTimeoutSeconds int                `json:"idleTimeoutSeconds"`
	MaxReuseAgeSeconds int                `json:"maxReuseAgeSeconds"`
	Hits               uint64             `json:"hits"`
	Misses             uint64             `json:"misses"`
	Evictions          uint64             `json:"evictions"`
	Invalidations      uint64             `json:"invalidations"`
	Paths              []QUICBulkIdlePath `json:"paths"`
}

func NewQUICBulkCache(m *Manager, r *Registry) *QUICBulkCache {
	return &QUICBulkCache{manager: m, registry: r, entries: map[network.Candidate]cachedBulkMux{}}
}
func (c *QUICBulkCache) State() QUICBulkCacheState {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := QUICBulkCacheState{IdleConnections: len(c.entries), Capacity: bulkCacheCapacity, IdleTimeoutSeconds: int(bulkCacheIdle.Seconds()), MaxReuseAgeSeconds: int(bulkCacheMaxAge.Seconds()), Hits: c.hits, Misses: c.misses, Evictions: c.evictions, Invalidations: c.invalidations, Paths: make([]QUICBulkIdlePath, 0, len(c.entries))}
	for k, v := range c.entries {
		s.Paths = append(s.Paths, QUICBulkIdlePath{Path: k.ID, Target: k.Target, Endpoint: k.Endpoint, Epoch: v.entry.epoch, IdleSince: v.idleSince, ExpiresAt: earlierBulkDeadline(v.idleSince.Add(bulkCacheIdle), v.entry.created.Add(bulkCacheMaxAge)), StreamsUsed: v.entry.streams})
	}
	sort.Slice(s.Paths, func(i, j int) bool { return s.Paths[i].Path < s.Paths[j].Path })
	return s
}
func (c *QUICBulkCache) dropLocked(k network.Candidate) {
	if v, ok := c.entries[k]; ok {
		delete(c.entries, k)
		_ = v.entry.conn.CloseWithError(0, "")
	}
}
func bulkEntryLocallyUsable(e *bulkMuxEntry, idleSince time.Time) bool {
	return e != nil && !e.active &&
		e.conn.Context().Err() == nil &&
		time.Since(idleSince) < bulkCacheIdle &&
		time.Since(e.created) < bulkCacheMaxAge &&
		e.streams <= maxBulkMuxStreams-bulkCacheReserveStreams-1
}
func (c *QUICBulkCache) validLocked(ctx context.Context, k network.Candidate, v cachedBulkMux) bool {
	e := v.entry
	if !bulkEntryLocallyUsable(e, v.idleSince) {
		return false
	}
	current, err := c.registry.Get(k.ID)
	if err != nil || current != k {
		return false
	}
	authCtx, cancel := context.WithTimeout(ctx, time.Second)
	trust, err := c.manager.authorize(authCtx, k.Target, k.Service)
	authErr := authCtx.Err()
	cancel()
	if err != nil || authErr != nil {
		return false
	}
	// Authorization may have blocked; re-check the registry and local state.
	latest, latestErr := c.registry.Get(k.ID)
	if latestErr != nil || latest != k {
		return false
	}
	if !bulkEntryLocallyUsable(e, v.idleSince) {
		return false
	}
	return trust.Epoch == e.epoch && e.conn.RemoteAddr().String() == k.Endpoint
}
func (c *QUICBulkCache) pruneLocked(ctx context.Context) {
	for k, v := range c.entries {
		if !c.validLocked(ctx, k, v) {
			c.dropLocked(k)
			c.invalidations++
		}
	}
}
func (c *QUICBulkCache) take(k network.Candidate, epoch uint64) *bulkMuxEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	// Per-entry authorization bounds itself in validLocked; no shared timeout.
	c.pruneLocked(context.Background())
	v, ok := c.entries[k]
	if !ok {
		c.misses++
		return nil
	}
	if v.entry.epoch != epoch {
		c.dropLocked(k)
		c.invalidations++
		c.misses++
		return nil
	}
	// A candidate may expire while pruneLocked scans other entries; re-check
	// local state and the registry immediately before exclusive handoff.
	current, err := c.registry.Get(k.ID)
	if err != nil || current != k || !bulkEntryLocallyUsable(v.entry, v.idleSince) {
		c.dropLocked(k)
		c.invalidations++
		c.misses++
		return nil
	}
	delete(c.entries, k)
	c.hits++
	return v.entry
}
func (c *QUICBulkCache) put(k network.Candidate, e *bulkMuxEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = e.conn.CloseWithError(0, "")
		return
	}
	// Per-entry authorization bounds itself in validLocked; no shared timeout.
	pruneCtx := context.Background()
	c.pruneLocked(pruneCtx)
	c.sequence++
	v := cachedBulkMux{entry: e, idleSince: time.Now(), order: c.sequence}
	if !c.validLocked(pruneCtx, k, v) {
		_ = e.conn.CloseWithError(0, "")
		c.invalidations++
		return
	}
	c.dropLocked(k)
	if len(c.entries) >= bulkCacheCapacity {
		var oldest network.Candidate
		var order uint64
		for key, entry := range c.entries {
			if order == 0 || entry.order < order {
				oldest = key
				order = entry.order
			}
		}
		c.dropLocked(oldest)
		c.evictions++
	}
	c.entries[k] = v
}

// Run only checks local state; existing QUIC keepalive is transport-level.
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
			c.pruneLocked(ctx)
			c.mu.Unlock()
		}
	}
}
func (c *QUICBulkCache) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for k := range c.entries {
		c.dropLocked(k)
	}
}

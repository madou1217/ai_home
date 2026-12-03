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
	entries                                map[network.PathVersion]cachedBulkMux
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
	return &QUICBulkCache{manager: m, registry: r, entries: map[network.PathVersion]cachedBulkMux{}}
}
func (c *QUICBulkCache) State() QUICBulkCacheState {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := QUICBulkCacheState{IdleConnections: len(c.entries), Capacity: bulkCacheCapacity, IdleTimeoutSeconds: int(bulkCacheIdle.Seconds()), MaxReuseAgeSeconds: int(bulkCacheMaxAge.Seconds()), Hits: c.hits, Misses: c.misses, Evictions: c.evictions, Invalidations: c.invalidations, Paths: make([]QUICBulkIdlePath, 0, len(c.entries))}
	for k, v := range c.entries {
		s.Paths = append(s.Paths, QUICBulkIdlePath{Path: k.Candidate.ID, Target: k.Candidate.Target, Endpoint: k.Candidate.Endpoint, Epoch: v.entry.epoch, IdleSince: v.idleSince, ExpiresAt: earlierBulkDeadline(v.idleSince.Add(bulkCacheIdle), v.entry.created.Add(bulkCacheMaxAge)), StreamsUsed: v.entry.streams})
	}
	sort.Slice(s.Paths, func(i, j int) bool { return s.Paths[i].Path < s.Paths[j].Path })
	return s
}

// detachLocked transfers ownership; callers close after unlocking.
func (c *QUICBulkCache) detachLocked(k network.PathVersion) *bulkMuxEntry {
	if v, ok := c.entries[k]; ok {
		delete(c.entries, k)
		return v.entry
	}
	return nil
}
func closeBulkEntries(entries []*bulkMuxEntry) {
	for _, e := range entries {
		if e != nil && e.conn != nil {
			_ = e.conn.CloseWithError(0, "")
		}
	}
}
func (c *QUICBulkCache) pruneLocalLocked() (removed []*bulkMuxEntry) {
	for k, v := range c.entries {
		if !bulkEntryLocallyUsable(v.entry, v.idleSince) {
			removed = append(removed, c.detachLocked(k))
			c.invalidations++
		}
	}
	return
}
func bulkEntryLocallyUsable(e *bulkMuxEntry, idleSince time.Time) bool {
	return e != nil && e.conn != nil && !e.active &&
		e.conn.Context().Err() == nil &&
		time.Since(idleSince) < bulkCacheIdle &&
		time.Since(e.created) < bulkCacheMaxAge &&
		bulkEntryAdmissible(e)
}
func (c *QUICBulkCache) valid(ctx context.Context, version network.PathVersion, v cachedBulkMux) bool {
	k := version.Candidate
	e := v.entry
	if !bulkEntryLocallyUsable(e, v.idleSince) {
		return false
	}
	if version.Revision == 0 || e.version != version {
		return false
	}
	if err := c.registry.CheckVersions(ctx, e.version); err != nil {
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
	if err := c.registry.CheckVersions(ctx, e.version); err != nil {
		return false
	}
	if !bulkEntryLocallyUsable(e, v.idleSince) {
		return false
	}
	return trust.Epoch == e.epoch && e.conn.RemoteAddr().String() == k.Endpoint
}

// Only the requested generation is detached and validated on the critical
// path. Other paths are checked by periodic pruning, never under the mutex.
func (c *QUICBulkCache) take(ctx context.Context, version network.PathVersion, epoch uint64) *bulkMuxEntry {
	k := version
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	removed := c.pruneLocalLocked()
	v, ok := c.entries[k]
	if ok {
		c.detachLocked(k)
	} else {
		c.misses++
	}
	c.mu.Unlock()
	closeBulkEntries(removed)
	if !ok {
		return nil
	}
	valid := v.entry.version == version && v.entry.epoch == epoch && c.valid(ctx, k, v) && ctx.Err() == nil
	c.mu.Lock()
	if !valid || c.closed || !bulkEntryLocallyUsable(v.entry, v.idleSince) {
		c.invalidations++
		c.misses++
		c.mu.Unlock()
		closeBulkEntries([]*bulkMuxEntry{v.entry})
		return nil
	}
	c.hits++
	c.mu.Unlock()
	return v.entry
}

func (c *QUICBulkCache) put(candidate network.Candidate, e *bulkMuxEntry) {
	k := e.version
	if k.Candidate != candidate {
		closeBulkEntries([]*bulkMuxEntry{e})
		return
	}
	v := cachedBulkMux{entry: e, idleSince: time.Now()}
	// The incoming entry is exclusively owned until inserted.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	valid := c.valid(ctx, k, v)
	c.mu.Lock()
	if c.closed || !valid || !bulkEntryLocallyUsable(e, v.idleSince) {
		if !c.closed {
			c.invalidations++
		}
		c.mu.Unlock()
		closeBulkEntries([]*bulkMuxEntry{e})
		return
	}
	removed := c.pruneLocalLocked()
	c.sequence++
	v.order = c.sequence
	if prior := c.detachLocked(k); prior != nil {
		removed = append(removed, prior)
	}
	if len(c.entries) >= bulkCacheCapacity {
		var oldest network.PathVersion
		var order uint64
		for key, entry := range c.entries {
			if order == 0 || entry.order < order {
				oldest = key
				order = entry.order
			}
		}
		removed = append(removed, c.detachLocked(oldest))
		c.evictions++
	}
	c.entries[k] = v
	c.mu.Unlock()
	closeBulkEntries(removed)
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
			c.prune(ctx)
		}
	}
}
func (c *QUICBulkCache) Close() {
	c.mu.Lock()
	c.closed = true
	removed := make([]*bulkMuxEntry, 0, len(c.entries))
	for k := range c.entries {
		removed = append(removed, c.detachLocked(k))
	}
	c.mu.Unlock()
	closeBulkEntries(removed)
}

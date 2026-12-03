package networkfabric

import (
	"context"

	"github.com/madou1217/ai_home/core/network"
)

// Snapshot mutable entry fields under the cache mutex. Trust and registry
// reads can block, so validate the copy outside the lock. A generation check
// prevents stale pruning from closing a borrowed or reinserted connection.
func (c *QUICBulkCache) prune(ctx context.Context) {
	type snapshot struct {
		key   network.PathVersion
		value cachedBulkMux
	}
	c.mu.Lock()
	items := make([]snapshot, 0, len(c.entries))
	for k, v := range c.entries {
		copyEntry := *v.entry
		v.entry = &copyEntry
		items = append(items, snapshot{k, v})
	}
	c.mu.Unlock()
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if c.valid(ctx, item.key, item.value) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		current, ok := c.entries[item.key]
		var removed *bulkMuxEntry
		if ok && current.order == item.value.order {
			removed = c.detachLocked(item.key)
			c.invalidations++
		}
		c.mu.Unlock()
		closeBulkEntries([]*bulkMuxEntry{removed})
	}
}

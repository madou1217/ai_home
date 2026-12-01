package networkfabric

import (
	"context"
	"net"

	"github.com/madou1217/ai_home/core/network"
)

// reserveLane gives one operation exclusive access to the lane's counters
// and connection. Reserve capacity before any blocking authorization or I/O.
func (p *QUICBulkPool) reserveLane(c network.Candidate, existingOnly bool) (*bulkMuxEntry, func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, nil, net.ErrClosed
	}
	if p.busy[c] {
		return nil, nil, ErrCapacity
	}
	entry := p.entries[c]
	if entry != nil && entry.active {
		return nil, nil, ErrCapacity
	}
	if entry == nil {
		if existingOnly {
			return nil, nil, nil
		}
		count := len(p.entries)
		for k := range p.busy {
			if p.entries[k] == nil {
				count++
			}
		}
		if count >= 2 {
			return nil, nil, ErrCapacity
		}
	}
	p.busy[c] = true
	p.operations.Add(1)
	return entry, func() {
		p.mu.Lock()
		delete(p.busy, c)
		p.mu.Unlock()
		p.operations.Done()
	}, nil
}

func (p *QUICBulkPool) laneContext(ctx context.Context) (context.Context, func()) {
	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.life, cancel)
	if p.life.Err() != nil {
		cancel()
	}
	return life, func() { stop(); cancel() }
}

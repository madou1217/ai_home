package sessioninventory

import (
	"context"
	"sync"
)

// A worker panic must fail the entire discovery, not crash the HTTP server
// or publish partial results. Join first, then unwind on the caller's stack
// where the shared read view already handles discovery failures.
type probeGroup struct {
	wg     sync.WaitGroup
	once   sync.Once
	failed any
}

func (g *probeGroup) goProbe(probe func()) {
	g.wg.Go(func() {
		defer func() {
			if v := recover(); v != nil {
				g.once.Do(func() { g.failed = v })
			}
		}()
		probe()
	})
}

func (g *probeGroup) wait() {
	g.wg.Wait()
	if g.failed != nil {
		panic(g.failed)
	}
}

// Limit concurrent hook reads, transcript tails and tmux captures. Workers
// own disjoint output slots so completion order never changes row order.
func forRows(ctx context.Context, count int, visit func(int)) {
	var workers probeGroup
	n := min(count, 4)
	for offset := range n {
		workers.goProbe(func() {
			for index := offset; index < count && ctx.Err() == nil; index += n {
				visit(index)
			}
		})
	}
	workers.wait()
}

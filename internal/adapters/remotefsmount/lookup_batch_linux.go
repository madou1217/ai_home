//go:build linux

package remotefsmount

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const lookupCollectWindow = 500 * time.Microsecond
const lookupWorkers = 8
const lookupQueueLimit = 256

type lookupWaiter struct {
	ctx     context.Context
	request p.MountPathRequest
	done    chan lookupReply
}
type lookupReply struct {
	metadata p.MountMetadata
	err      error
}
type lookupBatcher struct {
	ctx      context.Context
	client   *leasedClient
	status   *WatchStatus
	incoming chan *lookupWaiter
	batches  chan []*lookupWaiter
	workers  sync.WaitGroup
	done     chan struct{}
}

func newLookupBatcher(ctx context.Context, c *leasedClient, status *WatchStatus) *lookupBatcher {
	b := &lookupBatcher{ctx: ctx, client: c, status: status, incoming: make(chan *lookupWaiter, lookupQueueLimit), batches: make(chan []*lookupWaiter, 8), done: make(chan struct{})}
	b.workers.Add(lookupWorkers)
	for i := 0; i < lookupWorkers; i++ {
		go b.worker()
	}
	go b.collect()
	return b
}
func (b *lookupBatcher) wait() { <-b.done; b.workers.Wait() }
func (b *lookupBatcher) lookup(ctx context.Context, r p.MountPathRequest, out *p.MountMetadata) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.ctx.Err(); err != nil {
		return err
	}
	// No batching latency for old peers. FUSE retains zero attribute TTL.
	if !b.client.batchSupported("") {
		return b.client.call(ctx, b.client.workspace, p.OperationMountLookup, r, out, false)
	}
	if r.Path == "." {
		if r.Identity != "" && r.Identity != b.client.root {
			return p.NewProtocolError(p.CodeStaleHandle, "mount root identity differs")
		}
		r.Identity = b.client.root
	}
	w := &lookupWaiter{ctx: ctx, request: r, done: make(chan lookupReply, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.ctx.Done():
		return b.ctx.Err()
	case b.incoming <- w:
	default:
		// Bound memory rather than queue an unbounded metadata flood.
		// A standalone read is still safe; the Hub bounds concurrent RPC.
		return b.client.call(ctx, b.client.workspace, p.OperationMountLookup, r, out, false)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.ctx.Done():
		return b.ctx.Err()
	case r := <-w.done:
		if r.err == nil {
			*out = r.metadata
		}
		return r.err
	}
}
func (b *lookupBatcher) collect() {
	defer close(b.done)
	defer close(b.batches)
	var carry *lookupWaiter
	for {
		first := carry
		carry = nil
		if first == nil {
			select {
			case <-b.ctx.Done():
				return
			case first = <-b.incoming:
			}
		}
		batch := []*lookupWaiter{first}
		size := lookupItemSize(first.request)
		timer := time.NewTimer(lookupCollectWindow)
	collecting:
		for len(batch) < p.MaxMountLookupBatch {
			select {
			case <-b.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				break collecting
			case next := <-b.incoming:
				// Bound actual encoded JSON size, including escaping.
				n := lookupItemSize(next.request)
				if size+n > p.MaxMountLookupBatchBytes-1024 {
					carry = next
					break collecting
				}
				batch = append(batch, next)
				size += n
			}
		}
		timer.Stop()
		select {
		case <-b.ctx.Done():
			return
		case b.batches <- batch:
		}
	}
}
func lookupItemSize(r p.MountPathRequest) int {
	raw, _ := json.Marshal(r)
	return len(raw) + 1
}
func (b *lookupBatcher) worker() {
	defer b.workers.Done()
	for batch := range b.batches {
		if b.ctx.Err() != nil {
			return
		}
		b.flush(batch)
	}
}
func (b *lookupBatcher) flush(batch []*lookupWaiter) {
	// Deduplicate only overlapping identical requests within one flush.
	// No cache, negative result retention, or stale/offline fallback.
	items := make([]p.MountPathRequest, 0, len(batch))
	indices := make(map[p.MountPathRequest]int)
	live := make([]*lookupWaiter, 0, len(batch))
	for _, w := range batch {
		if w.ctx.Err() != nil {
			continue
		}
		live = append(live, w)
		if _, ok := indices[w.request]; !ok {
			indices[w.request] = len(items)
			items = append(items, w.request)
		}
	}
	if len(items) == 0 {
		return
	}
	answers := make([]lookupReply, len(items))
	finish := func() {
		for _, w := range live {
			w.done <- answers[indices[w.request]]
		}
	}
	b.status.LookupCoalesced.Add(uint64(len(live) - len(items)))
	budget, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancel()
	single := func(i int) {
		answers[i].err = b.client.call(budget, b.client.workspace, p.OperationMountLookup, items[i], &answers[i].metadata, false)
	}
	if len(items) == 1 {
		single(0)
		finish()
		return
	}
	b.status.LookupBatches.Add(1)
	b.status.LookupBatchItems.Add(uint64(len(items)))
	var response p.MountLookupBatchResult
	err := b.client.call(budget, b.client.workspace, p.OperationMountLookupBatch, p.MountLookupBatchRequest{Items: items}, &response, false)
	if p.ErrorCode(err) == p.CodeUnsupportedOperation || p.ErrorCode(err) == p.CodeCapabilityNotAllowed {
		// Explicit old-peer refusal, not a failed data read. Disable for
		// this lease and use fresh single lookups. No stale result fallback.
		b.client.disableBatch()
		for i := range items {
			single(i)
		}
		finish()
		return
	}
	if err == nil {
		if len(response.Items) != len(items) {
			err = errors.New("invalid lookup batch response count")
		} else {
			for i, r := range response.Items {
				if (r.Metadata == nil) == (r.Error == nil) {
					err = errors.New("invalid lookup batch item")
					break
				}
				if r.Error != nil {
					if r.Error.Code == "" {
						err = errors.New("invalid lookup batch error")
						break
					}
					answers[i].err = p.NewProtocolError(r.Error.Code, r.Error.Message)
				} else {
					if r.Metadata.Identity == "" || r.Metadata.Size < 0 || (items[i].Identity != "" && r.Metadata.Identity != items[i].Identity) {
						err = errors.New("invalid lookup batch identity")
						break
					}
					answers[i].metadata = *r.Metadata
				}
			}
		}
	}
	if err != nil {
		b.status.LookupBatchFailures.Add(1)
		for i := range answers {
			answers[i] = lookupReply{err: err}
		}
	}
	finish()
}

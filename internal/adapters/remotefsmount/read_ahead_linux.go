//go:build linux

package remotefsmount

import (
	"context"
	"sync"
	"syscall"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const (
	readAheadChunkSize   = p.RemoteFSMaxRead // 1 MiB aligned chunks
	readAheadWindow      = 3                 // up to 3 concurrent 1 MiB chunks per sequential handle
	readAheadGlobalLimit = 16 * 1024 * 1024  // 16 MiB global cap across all open handles on a mount
)

type raChunk struct {
	offset int64
	done   chan struct{}
	data   []byte
	eof    bool
	errno  syscall.Errno
	bytes  int64
}

type handleReadAhead struct {
	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	chunks      map[int64]*raChunk
	lastReadEnd int64
	epoch       uint64
	closed      bool
}

func newHandleReadAhead(epoch uint64) *handleReadAhead {
	ctx, cancel := context.WithCancel(context.Background())
	return &handleReadAhead{
		ctx:    ctx,
		cancel: cancel,
		chunks: make(map[int64]*raChunk, readAheadWindow+1),
		epoch:  epoch,
	}
}

func (ra *handleReadAhead) reset(v *volume, newEpoch uint64) {
	if ra == nil {
		return
	}
	ra.mu.Lock()
	oldCancel := ra.cancel
	var freed int64
	for k, c := range ra.chunks {
		freed += c.bytes
		delete(ra.chunks, k)
	}
	if !ra.closed {
		ra.ctx, ra.cancel = context.WithCancel(context.Background())
	}
	ra.epoch = newEpoch
	ra.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	if freed > 0 && v != nil {
		v.raBytes.Add(-freed)
	}
}

func (ra *handleReadAhead) close(v *volume) {
	if ra == nil {
		return
	}
	ra.mu.Lock()
	ra.closed = true
	oldCancel := ra.cancel
	var freed int64
	for k, c := range ra.chunks {
		freed += c.bytes
		delete(ra.chunks, k)
	}
	ra.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	if freed > 0 && v != nil {
		v.raBytes.Add(-freed)
	}
}

func (h *handle) startChunkLocked(chunkIdx int64, handleID string, baseCtx context.Context) *raChunk {
	c := &raChunk{
		offset: chunkIdx * int64(readAheadChunkSize),
		done:   make(chan struct{}),
	}
	h.ra.chunks[chunkIdx] = c
	go func() {
		defer close(c.done)
		var r p.RemoteFSReadResult
		req := p.MountReadRequest{
			MountHandleRequest: p.MountHandleRequest{Handle: handleID},
			Offset:             c.offset,
			Length:             readAheadChunkSize,
		}
		errno := h.v.call(baseCtx, p.OperationMountRead, req, &r)
		if errno != 0 {
			c.errno = errno
			return
		}
		if len(r.Data) > req.Length || (len(r.Data) < req.Length && !r.EOF) {
			c.errno = syscall.EIO
			return
		}
		c.data = r.Data
		c.eof = r.EOF
		c.bytes = int64(len(r.Data))
		if h.v != nil && c.bytes > 0 {
			h.v.raBytes.Add(c.bytes)
		}
	}()
	return c
}

// readPipelined serves a read from the handle's sliding 1 MiB chunk window and
// launches concurrent background prefetches when sequential reading or a
// multi-MiB file size is observed.
func (h *handle) readPipelined(ctx context.Context, destLen int, off int64) ([]byte, bool, syscall.Errno) {
	if h.ra == nil {
		return nil, false, 0
	}
	curEpoch := h.v.currentDataEpoch(h.path)
	h.ra.mu.Lock()
	if h.ra.closed {
		h.ra.mu.Unlock()
		return nil, false, syscall.EBADF
	}
	if h.ra.epoch != curEpoch {
		h.ra.mu.Unlock()
		h.ra.reset(h.v, curEpoch)
		h.ra.mu.Lock()
		if h.ra.closed {
			h.ra.mu.Unlock()
			return nil, false, syscall.EBADF
		}
	}

	chunkIdx := off / int64(readAheadChunkSize)
	inChunkOff := int(off % int64(readAheadChunkSize))

	// Evict chunks strictly behind the current chunk to keep memory bounded.
	var freed int64
	for idx, old := range h.ra.chunks {
		if idx < chunkIdx {
			select {
			case <-old.done:
				freed += old.bytes
			default:
			}
			delete(h.ra.chunks, idx)
		}
	}
	if freed > 0 && h.v != nil {
		h.v.raBytes.Add(-freed)
	}

	handleID := h.id
	baseCtx := h.ra.ctx
	chunk := h.ra.chunks[chunkIdx]
	if chunk == nil {
		chunk = h.startChunkLocked(chunkIdx, handleID, baseCtx)
	}

	// Launch pipelined read-ahead chunks when sequential access or known
	// multi-chunk file size indicates upcoming reads.
	knownSize := h.expected.Size
	sequential := (off == 0 && knownSize > int64(readAheadChunkSize)) ||
		(off > 0 && off >= h.ra.lastReadEnd && off <= h.ra.lastReadEnd+int64(readAheadChunkSize))
	if sequential {
		for k := int64(1); k < readAheadWindow; k++ {
			nextIdx := chunkIdx + k
			nextOff := nextIdx * int64(readAheadChunkSize)
			if knownSize > 0 && nextOff >= knownSize {
				break
			}
			if _, exists := h.ra.chunks[nextIdx]; exists {
				continue
			}
			if h.v != nil && h.v.raBytes.Load()+int64(len(h.ra.chunks)*readAheadChunkSize) >= readAheadGlobalLimit {
				break
			}
			h.startChunkLocked(nextIdx, handleID, baseCtx)
		}
	}
	h.ra.mu.Unlock()

	rpcCtx, cancel := fuseRPCContext(ctx)
	defer cancel()
	select {
	case <-chunk.done:
	case <-rpcCtx.Done():
		return nil, false, errnoFor(rpcCtx.Err())
	}
	if chunk.errno != 0 {
		// Remove failed chunk so subsequent reads or reopen recovery retry cleanly.
		h.ra.mu.Lock()
		if h.ra.chunks[chunkIdx] == chunk {
			delete(h.ra.chunks, chunkIdx)
		}
		h.ra.mu.Unlock()
		return nil, false, chunk.errno
	}

	// Update sequential cursor.
	if inChunkOff >= len(chunk.data) {
		h.ra.mu.Lock()
		h.ra.lastReadEnd = off
		h.ra.mu.Unlock()
		return nil, true, 0
	}
	avail := len(chunk.data) - inChunkOff
	n := min(destLen, avail)
	slice := chunk.data[inChunkOff : inChunkOff+n]
	eof := chunk.eof && (inChunkOff+n >= len(chunk.data))
	h.ra.mu.Lock()
	if off+int64(n) > h.ra.lastReadEnd {
		h.ra.lastReadEnd = off + int64(n)
	}
	h.ra.mu.Unlock()
	return slice, eof, 0
}

// releasePool dispatches read-only OperationMountRelease calls asynchronously
// so close(ro_fd) does not incur a full WAN RTT. Pending releases are drained
// synchronously on mount shutdown before lease retirement.
type releasePool struct {
	v      *volume
	jobs   chan string
	wg     sync.WaitGroup
	mu     sync.Mutex
	closed bool
}

func newReleasePool(v *volume, workers, queue int) *releasePool {
	rp := &releasePool{
		v:    v,
		jobs: make(chan string, queue),
	}
	rp.wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer rp.wg.Done()
			for id := range rp.jobs {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = rp.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: id}, nil)
				cancel()
			}
		}()
	}
	return rp
}

func (rp *releasePool) Enqueue(ctx context.Context, handleID string) syscall.Errno {
	if rp == nil || handleID == "" {
		return 0
	}
	rp.mu.Lock()
	if rp.closed {
		rp.mu.Unlock()
		return rp.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: handleID}, nil)
	}
	select {
	case rp.jobs <- handleID:
		rp.mu.Unlock()
		return 0
	default:
		rp.mu.Unlock()
		// Queue full: fall back synchronously so open handles stay bounded.
		return rp.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: handleID}, nil)
	}
}

func (rp *releasePool) Drain() {
	if rp == nil {
		return
	}
	rp.mu.Lock()
	if rp.closed {
		rp.mu.Unlock()
		return
	}
	rp.closed = true
	close(rp.jobs)
	rp.mu.Unlock()
	rp.wg.Wait()
}

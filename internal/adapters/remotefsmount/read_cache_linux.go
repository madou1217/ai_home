//go:build linux

package remotefsmount

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"strings"
	"sync"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const readCacheBytes = 16 * 1024 * 1024
const readCacheEntries = 256
const readCacheMinBytes = 4096

type readCacheKey struct {
	lease, handle string
	offset        int64
	length        int
}
type readCacheEntry struct {
	key    readCacheKey
	value  p.RemoteFSReadResult
	digest string
}
type verifiedReadCache struct {
	mu          sync.Mutex
	items       map[readCacheKey]*list.Element
	handlePaths map[string]string
	order       *list.List
	bytes       int
	status      *WatchStatus
}

func newVerifiedReadCache(status *WatchStatus) *verifiedReadCache {
	return &verifiedReadCache{
		items:       make(map[readCacheKey]*list.Element),
		handlePaths: make(map[string]string),
		order:       list.New(),
		status:      status,
	}
}
func (c *verifiedReadCache) get(k readCacheKey) (readCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.items[k]
	if e == nil {
		return readCacheEntry{}, false
	}
	c.order.MoveToFront(e)
	return e.Value.(readCacheEntry), true
}
func (c *verifiedReadCache) remove(e *list.Element) {
	entry := e.Value.(readCacheEntry)
	c.bytes -= len(entry.value.Data)
	delete(c.items, entry.key)
	c.order.Remove(e)
}
func (c *verifiedReadCache) put(k readCacheKey, v p.RemoteFSReadResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.items[k]; old != nil {
		c.remove(old)
	}
	if len(v.Data) < readCacheMinBytes || len(v.Data) > p.RemoteFSMaxRead {
		return
	}
	// Entries are immutable; never share the consumer's writable buffer.
	v.Data = append([]byte(nil), v.Data...)
	sum := sha256.Sum256(v.Data)
	e := c.order.PushFront(readCacheEntry{key: k, value: v, digest: hex.EncodeToString(sum[:])})
	c.items[k] = e
	c.bytes += len(v.Data)
	for c.bytes > readCacheBytes || len(c.items) > readCacheEntries {
		c.remove(c.order.Back())
	}
}
func (c *verifiedReadCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = make(map[readCacheKey]*list.Element)
	c.handlePaths = make(map[string]string)
	c.order.Init()
	c.bytes = 0
}
func (c *verifiedReadCache) dropHandle(h string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.handlePaths, h)
	for k, e := range c.items {
		if k.handle == h {
			c.remove(e)
		}
	}
}

func normalizeCachePath(raw string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if cleaned == "" {
		return ""
	}
	cleaned = path.Clean(cleaned)
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func cachePathMatches(bound, target string) bool {
	if strings.EqualFold(bound, target) {
		return true
	}
	lb := strings.ToLower(bound)
	lt := strings.ToLower(target)
	return strings.HasPrefix(lb, lt+"/")
}

// BindHandlePath associates an open RemoteFS handle with its normalized
// workspace-relative path so targeted watch invalidations drop only affected
// cache entries.
func (c *verifiedReadCache) BindHandlePath(handle, filePath string) {
	if c == nil || handle == "" {
		return
	}
	normalized := normalizeCachePath(filePath)
	if normalized == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlePaths[handle] = normalized
}

// InvalidatePath drops verified read-cache entries affected by a remote watch
// mutation on targetPath (including descendants and case-folded matches).
// Entries whose handle path is unknown are conservatively dropped so watch
// events never leave stale cached blocks behind.
func (c *verifiedReadCache) InvalidatePath(targetPath string) {
	if c == nil {
		return
	}
	normalized := normalizeCachePath(targetPath)
	if normalized == "" {
		c.clear()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.items {
		bound, known := c.handlePaths[k.handle]
		if !known || cachePathMatches(bound, normalized) {
			c.remove(e)
		}
	}
}

// InvalidateAll drops all verified read-cache entries on watch reset or tree
// invalidation.
func (c *verifiedReadCache) InvalidateAll() {
	if c == nil {
		return
	}
	c.clear()
}
func (l *leasedClient) conditionalSupported(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.closed && l.lease != "" && (id == "" || id == l.lease) && l.conditionalRead
}
func (l *leasedClient) cacheScope() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || !l.conditionalRead {
		return ""
	}
	return l.lease
}
func (l *leasedClient) cacheStore(k readCacheKey, v p.RemoteFSReadResult) {
	// Hold the lease lock across insertion so retirement cannot be
	// followed by reinsertion of a retired scope.
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed && l.conditionalRead && k.lease == l.lease {
		l.cache.put(k, v)
	}
}
func validReadResult(req p.MountReadRequest, r p.RemoteFSReadResult) bool {
	if req.Offset < 0 || req.Length < 1 || req.Length > p.RemoteFSMaxRead || r.Metadata.Kind != "file" || r.Metadata.Size < 0 || len(r.Data) > req.Length {
		return false
	}
	remaining := max(int64(0), r.Metadata.Size-req.Offset)
	n := min(int64(req.Length), remaining)
	return int64(len(r.Data)) == n && r.EOF == (remaining <= int64(req.Length))
}
func (l *leasedClient) readVerified(ctx context.Context, r p.MountReadRequest, out *p.RemoteFSReadResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lease := l.cacheScope()
	key := readCacheKey{lease: lease, handle: r.Handle, offset: r.Offset, length: r.Length}
	if lease == "" || r.Length < readCacheMinBytes || r.Length > p.RemoteFSMaxRead {
		return l.call(ctx, l.workspace, p.OperationMountRead, r, out, false)
	}
	fail := func(e error) error {
		l.cache.status.VerifiedReadFailures.Add(1)
		l.cache.dropHandle(r.Handle)
		return e
	}
	current, ok := l.cache.get(key)
	if ok {
		var response p.MountConditionalReadResult
		req := p.MountConditionalReadRequest{MountReadRequest: r, KnownSHA256: current.digest, KnownMetadata: current.value.Metadata, KnownEOF: current.value.EOF, KnownLength: len(current.value.Data)}
		err := l.call(ctx, l.workspace, p.OperationMountReadConditional, req, &response, false)
		if p.ErrorCode(err) == p.CodeUnsupportedOperation {
			// Older Hub or newly reconnected authority: only a fresh
			// ordinary read is allowed, never reuse cached bytes.
			l.cache.dropHandle(r.Handle)
		} else if err != nil {
			return fail(err)
		} else {
			if err = ctx.Err(); err != nil {
				return fail(err)
			}
			if l.cacheScope() != lease {
				return fail(p.NewProtocolError(p.CodeStaleHandle, "conditional read scope changed"))
			}
			value := response.RemoteFSReadResult
			if response.Unchanged {
				if len(value.Data) != 0 || response.SHA256 != current.digest || response.Length != len(current.value.Data) || value.Metadata != current.value.Metadata || value.EOF != current.value.EOF {
					return fail(errors.New("invalid unchanged read proof"))
				}
				value.Data = append([]byte(nil), current.value.Data...)
				if !validReadResult(r, value) {
					return fail(errors.New("invalid verified cached read range"))
				}
				*out = value
				l.cache.status.VerifiedReadHits.Add(1)
				l.cache.status.VerifiedReadBytesAvoided.Add(uint64(len(value.Data)))
				return nil
			}
			sum := sha256.Sum256(value.Data)
			if response.Length != len(value.Data) || response.SHA256 != hex.EncodeToString(sum[:]) || !validReadResult(r, value) {
				return fail(errors.New("invalid changed read proof"))
			}
			*out = value
			l.cacheStore(key, value)
			l.cache.status.VerifiedReadMisses.Add(1)
			return nil
		}
	}
	var value p.RemoteFSReadResult
	if err := l.call(ctx, l.workspace, p.OperationMountRead, r, &value, false); err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if !validReadResult(r, value) {
		return fail(errors.New("invalid authority read range"))
	}
	*out = value
	l.cacheStore(key, value)
	l.cache.status.VerifiedReadMisses.Add(1)
	return nil
}

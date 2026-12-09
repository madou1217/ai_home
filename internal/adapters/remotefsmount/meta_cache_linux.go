//go:build linux

package remotefsmount

import (
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const (
	metaCacheMaxEntries      = 8192
	metaCacheMaxDirs         = 512
	metaCachePositiveTTL     = 15 * time.Second
	metaCacheNegativeTTL     = 3 * time.Second
	metaCacheDirTTL          = 15 * time.Second
	metaCacheSmallContentCap = 4 * 1024 * 1024
)

type metaCacheEntry struct {
	md             p.MountMetadata
	parentIdentity string
	negative       bool
	expiresAt      time.Time
	gen            uint64
}

type dirCacheEntry struct {
	identity  string
	entries   []fuse.DirEntry
	expiresAt time.Time
	gen       uint64
}

type smallContentEntry struct {
	md        p.MountMetadata
	data      []byte
	expiresAt time.Time
	gen       uint64
}

// watchMetaCache is a bounded, generation-fenced userspace metadata, directory
// listing, and small-file content cache enabled ONLY on watched mounts while
// the RemoteWatch cursor is live and healthy. Linux FUSE keeps zero kernel
// EntryTimeout/AttrTimeout/NegativeTimeout so live directory dentries never
// break getcwd(), while warm path traversals and directory scans resolve in
// microseconds with zero WAN round-trips.
type watchMetaCache struct {
	online    atomic.Bool
	gen       atomic.Uint64
	dataEpoch atomic.Uint64

	mu                sync.RWMutex
	caseInsensitive   bool
	entries           map[string]metaCacheEntry
	dirs              map[string]dirCacheEntry
	smallFiles        map[string]smallContentEntry
	pathEpochs        map[string]uint64
	smallContentBytes int
}

func newWatchMetaCache(caseInsensitive bool) *watchMetaCache {
	c := &watchMetaCache{
		caseInsensitive: caseInsensitive,
		entries:         make(map[string]metaCacheEntry, 256),
		dirs:            make(map[string]dirCacheEntry, 32),
		smallFiles:      make(map[string]smallContentEntry, 64),
		pathEpochs:      make(map[string]uint64, 64),
	}
	c.gen.Store(1)
	c.dataEpoch.Store(1)
	c.online.Store(true)
	return c
}

func normalizeMetaPath(raw string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if cleaned == "" || cleaned == "." || cleaned == "/" {
		return "."
	}
	cleaned = path.Clean(cleaned)
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return "."
	}
	return cleaned
}

func metaParentPath(norm string) string {
	if norm == "." {
		return "."
	}
	parent := path.Dir(norm)
	if parent == "" || parent == "/" {
		return "."
	}
	return parent
}

func (c *watchMetaCache) Online() bool {
	return c != nil && c.online.Load()
}

func (c *watchMetaCache) SetOnline(online bool) {
	if c == nil {
		return
	}
	if !online {
		c.online.Store(false)
		c.InvalidateAll()
		return
	}
	c.online.Store(true)
}

func (c *watchMetaCache) SetCaseInsensitive(v bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.caseInsensitive = v
	c.mu.Unlock()
}

func (c *watchMetaCache) DataEpoch() uint64 {
	if c == nil {
		return 0
	}
	return c.dataEpoch.Load()
}

func (c *watchMetaCache) BumpDataEpoch() {
	if c == nil {
		return
	}
	c.dataEpoch.Add(1)
}

// PathEpoch returns a composite monotonic epoch for rawPath that advances
// whenever rawPath itself is invalidated/mutated OR when a full watch reset
// occurs, without invalidating unrelated files on concurrent bulk writes.
func (c *watchMetaCache) PathEpoch(rawPath string) uint64 {
	if c == nil {
		return 0
	}
	key := normalizeMetaPath(rawPath)
	base := c.gen.Load() << 32
	c.mu.RLock()
	pe := c.pathEpochs[key]
	c.mu.RUnlock()
	return base | (pe & 0xffffffff)
}

func (c *watchMetaCache) bumpPathEpochLocked(key string) {
	if len(c.pathEpochs) >= metaCacheMaxEntries {
		c.pathEpochs = make(map[string]uint64, 64)
		c.gen.Add(1)
		return
	}
	c.pathEpochs[key]++
}

func (c *watchMetaCache) BumpPathEpoch(rawPath string) {
	if c == nil {
		return
	}
	key := normalizeMetaPath(rawPath)
	c.mu.Lock()
	c.bumpPathEpochLocked(key)
	c.mu.Unlock()
}

// InvalidateAll drops all cached metadata, directory listings, and small-file
// bodies in O(1) via generation fencing plus map reset.
func (c *watchMetaCache) InvalidateAll() {
	if c == nil {
		return
	}
	c.gen.Add(1)
	c.dataEpoch.Add(1)
	c.mu.Lock()
	c.entries = make(map[string]metaCacheEntry, 256)
	c.dirs = make(map[string]dirCacheEntry, 32)
	c.smallFiles = make(map[string]smallContentEntry, 64)
	c.pathEpochs = make(map[string]uint64, 64)
	c.smallContentBytes = 0
	c.mu.Unlock()
}

func metaPathAffected(candidate, target string, caseInsensitive bool) bool {
	if target == "." {
		return true
	}
	if !caseInsensitive {
		return candidate == target || strings.HasPrefix(candidate, target+"/")
	}
	lc := strings.ToLower(candidate)
	lt := strings.ToLower(target)
	return lc == lt || strings.HasPrefix(lc, lt+"/")
}

// InvalidatePath evicts targetPath, any descendants, small-file content, and
// its parent directory listing (so creations, deletions, and renames are
// immediately visible).
func (c *watchMetaCache) InvalidatePath(rawPath string, caseInsensitive bool) {
	if c == nil {
		return
	}
	target := normalizeMetaPath(rawPath)
	if target == "." {
		c.InvalidateAll()
		return
	}
	parent := metaParentPath(target)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bumpPathEpochLocked(target)
	ci := caseInsensitive || c.caseInsensitive
	delete(c.dirs, parent)
	delete(c.dirs, target)
	if ci {
		for k := range c.dirs {
			if metaPathAffected(k, target, true) || strings.EqualFold(k, parent) {
				delete(c.dirs, k)
			}
		}
		for k := range c.entries {
			if metaPathAffected(k, target, true) {
				c.bumpPathEpochLocked(k)
				delete(c.entries, k)
			}
		}
		for k, v := range c.smallFiles {
			if metaPathAffected(k, target, true) {
				c.bumpPathEpochLocked(k)
				c.smallContentBytes -= len(v.data)
				delete(c.smallFiles, k)
			}
		}
		return
	}
	delete(c.entries, target)
	prefix := target + "/"
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			c.bumpPathEpochLocked(k)
			delete(c.entries, k)
		}
	}
	for k := range c.dirs {
		if strings.HasPrefix(k, prefix) {
			delete(c.dirs, k)
		}
	}
	if v, ok := c.smallFiles[target]; ok {
		c.smallContentBytes -= len(v.data)
		delete(c.smallFiles, target)
	}
	for k, v := range c.smallFiles {
		if strings.HasPrefix(k, prefix) {
			c.bumpPathEpochLocked(k)
			c.smallContentBytes -= len(v.data)
			delete(c.smallFiles, k)
		}
	}
}

func (c *watchMetaCache) Get(rawPath, parentIdentity, expectedIdentity string) (p.MountMetadata, bool, bool) {
	if c == nil || !c.online.Load() {
		return p.MountMetadata{}, false, false
	}
	key := normalizeMetaPath(rawPath)
	curGen := c.gen.Load()
	now := time.Now()
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || entry.gen != curGen || !now.Before(entry.expiresAt) {
		return p.MountMetadata{}, false, false
	}
	if parentIdentity != "" && entry.parentIdentity != "" && entry.parentIdentity != parentIdentity {
		return p.MountMetadata{}, false, false
	}
	if entry.negative {
		if expectedIdentity != "" {
			return p.MountMetadata{}, false, false
		}
		return p.MountMetadata{}, true, true
	}
	if expectedIdentity != "" && entry.md.Identity != expectedIdentity {
		return p.MountMetadata{}, false, false
	}
	return entry.md, false, true
}

func (c *watchMetaCache) Put(rawPath, parentIdentity string, md p.MountMetadata) {
	if c == nil || !c.online.Load() || md.Identity == "" {
		return
	}
	key := normalizeMetaPath(rawPath)
	curGen := c.gen.Load()
	c.mu.Lock()
	defer c.mu.Unlock()
	if curGen != c.gen.Load() {
		return
	}
	if existing, ok := c.entries[key]; ok && parentIdentity == "" && existing.parentIdentity != "" {
		parentIdentity = existing.parentIdentity
	}
	if len(c.entries) >= metaCacheMaxEntries {
		// Simple bounded reset to avoid unbounded growth under giant tree walks.
		c.entries = make(map[string]metaCacheEntry, 256)
	}
	c.entries[key] = metaCacheEntry{
		md:             md,
		parentIdentity: parentIdentity,
		negative:       false,
		expiresAt:      time.Now().Add(metaCachePositiveTTL),
		gen:            curGen,
	}
}

func (c *watchMetaCache) PutNegative(rawPath, parentIdentity string) {
	if c == nil || !c.online.Load() {
		return
	}
	key := normalizeMetaPath(rawPath)
	if key == "." {
		return
	}
	curGen := c.gen.Load()
	c.mu.Lock()
	defer c.mu.Unlock()
	if curGen != c.gen.Load() {
		return
	}
	if len(c.entries) >= metaCacheMaxEntries {
		c.entries = make(map[string]metaCacheEntry, 256)
	}
	c.entries[key] = metaCacheEntry{
		parentIdentity: parentIdentity,
		negative:       true,
		expiresAt:      time.Now().Add(metaCacheNegativeTTL),
		gen:            curGen,
	}
	if v, ok := c.smallFiles[key]; ok {
		c.smallContentBytes -= len(v.data)
		delete(c.smallFiles, key)
	}
}

func (c *watchMetaCache) InvalidateParentDir(rawPath string) {
	if c == nil {
		return
	}
	parent := metaParentPath(normalizeMetaPath(rawPath))
	c.mu.Lock()
	delete(c.dirs, parent)
	if c.caseInsensitive {
		for k := range c.dirs {
			if strings.EqualFold(k, parent) {
				delete(c.dirs, k)
			}
		}
	}
	c.mu.Unlock()
}

func (c *watchMetaCache) GetDir(rawPath, identity string) ([]fuse.DirEntry, bool) {
	if c == nil || !c.online.Load() || identity == "" {
		return nil, false
	}
	key := normalizeMetaPath(rawPath)
	curGen := c.gen.Load()
	now := time.Now()
	c.mu.RLock()
	entry, ok := c.dirs[key]
	c.mu.RUnlock()
	if !ok || entry.gen != curGen || entry.identity != identity || !now.Before(entry.expiresAt) {
		return nil, false
	}
	out := make([]fuse.DirEntry, len(entry.entries))
	copy(out, entry.entries)
	return out, true
}

func (c *watchMetaCache) PutDir(rawPath, identity string, entries []fuse.DirEntry) {
	if c == nil || !c.online.Load() || identity == "" {
		return
	}
	key := normalizeMetaPath(rawPath)
	curGen := c.gen.Load()
	copied := make([]fuse.DirEntry, len(entries))
	copy(copied, entries)
	c.mu.Lock()
	defer c.mu.Unlock()
	if curGen != c.gen.Load() {
		return
	}
	if len(c.dirs) >= metaCacheMaxDirs {
		c.dirs = make(map[string]dirCacheEntry, 32)
	}
	c.dirs[key] = dirCacheEntry{
		identity:  identity,
		entries:   copied,
		expiresAt: time.Now().Add(metaCacheDirTTL),
		gen:       curGen,
	}
}

func (c *watchMetaCache) GetSmallContent(rawPath, expectedIdentity string) ([]byte, p.MountMetadata, uint64, bool) {
	if c == nil || !c.online.Load() || expectedIdentity == "" {
		return nil, p.MountMetadata{}, 0, false
	}
	key := normalizeMetaPath(rawPath)
	curGen := c.gen.Load()
	now := time.Now()
	c.mu.RLock()
	entry, ok := c.smallFiles[key]
	epoch := (curGen << 32) | (c.pathEpochs[key] & 0xffffffff)
	c.mu.RUnlock()
	if !ok || entry.gen != curGen || entry.md.Identity != expectedIdentity || !now.Before(entry.expiresAt) {
		return nil, p.MountMetadata{}, 0, false
	}
	return entry.data, entry.md, epoch, true
}

func (c *watchMetaCache) PutSmallContent(rawPath string, md p.MountMetadata, data []byte) {
	if c == nil || !c.online.Load() || md.Identity == "" || md.Kind != "file" || len(data) > p.MountInlineReadMaxBytes || int64(len(data)) != md.Size {
		return
	}
	key := normalizeMetaPath(rawPath)
	curGen := c.gen.Load()
	buf := append([]byte(nil), data...)
	c.mu.Lock()
	defer c.mu.Unlock()
	if curGen != c.gen.Load() {
		return
	}
	if old, ok := c.smallFiles[key]; ok {
		c.smallContentBytes -= len(old.data)
		delete(c.smallFiles, key)
	}
	if c.smallContentBytes+len(buf) > metaCacheSmallContentCap {
		c.smallFiles = make(map[string]smallContentEntry, 64)
		c.smallContentBytes = 0
	}
	c.smallFiles[key] = smallContentEntry{
		md:        md,
		data:      buf,
		expiresAt: time.Now().Add(metaCachePositiveTTL),
		gen:       curGen,
	}
	c.smallContentBytes += len(buf)
}

func (c *watchMetaCache) EvictSmallContent(rawPath string) {
	if c == nil {
		return
	}
	key := normalizeMetaPath(rawPath)
	c.mu.Lock()
	c.bumpPathEpochLocked(key)
	if old, ok := c.smallFiles[key]; ok {
		c.smallContentBytes -= len(old.data)
		delete(c.smallFiles, key)
	}
	c.mu.Unlock()
}

package chatruntime

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxOpenHotFDs       = 16
	deltaSyncInterval   = 250 * time.Millisecond
	deltaSyncByteBudget = 64 * 1024
)

type hotFDEntry struct {
	sessionID     string
	path          string
	file          *os.File
	size          int64
	lastSeq       int64
	lastSyncAt    time.Time
	unsyncedBytes int64
}

type eventLogFDPool struct {
	mu      sync.Mutex
	handles map[string]*hotFDEntry
	lru     []string
}

func newEventLogFDPool() *eventLogFDPool {
	return &eventLogFDPool{
		handles: make(map[string]*hotFDEntry),
	}
}

func (p *eventLogFDPool) moveLRUTailLocked(sessionID string) {
	for i, id := range p.lru {
		if id == sessionID {
			p.lru = append(p.lru[:i], p.lru[i+1:]...)
			break
		}
	}
	p.lru = append(p.lru, sessionID)
}

func (p *eventLogFDPool) removeLocked(sessionID string, flush bool) error {
	h, ok := p.handles[sessionID]
	if !ok {
		return nil
	}
	delete(p.handles, sessionID)
	for i, id := range p.lru {
		if id == sessionID {
			p.lru = append(p.lru[:i], p.lru[i+1:]...)
			break
		}
	}
	var syncErr error
	if flush && h.unsyncedBytes > 0 {
		syncErr = h.file.Sync()
	}
	closeErr := h.file.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func (p *eventLogFDPool) appendAndSync(
	sessionID, hotPath string,
	data []byte,
	maxSeq int64,
	forceSync bool,
	metrics *eventLogMetrics,
) (origSize int64, created bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	h, ok := p.handles[sessionID]
	if ok {
		// Detect external truncation, rename, or size change.
		if info, statErr := os.Stat(hotPath); statErr != nil || info.Size() != h.size || h.path != hotPath {
			_ = p.removeLocked(sessionID, false)
			ok = false
		}
	}
	if !ok {
		if info, statErr := os.Stat(hotPath); statErr == nil {
			origSize = info.Size()
		} else if os.IsNotExist(statErr) {
			created = true
		} else {
			return 0, false, statErr
		}
		f, openErr := os.OpenFile(hotPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if openErr != nil {
			return origSize, created, openErr
		}
		for len(p.lru) >= maxOpenHotFDs {
			_ = p.removeLocked(p.lru[0], true)
		}
		h = &hotFDEntry{
			sessionID:  sessionID,
			path:       hotPath,
			file:       f,
			size:       origSize,
			lastSyncAt: time.Now(),
		}
		p.handles[sessionID] = h
		p.lru = append(p.lru, sessionID)
	} else {
		origSize = h.size
		p.moveLRUTailLocked(sessionID)
	}

	n, writeErr := h.file.Write(data)
	if writeErr != nil {
		_ = p.removeLocked(sessionID, false)
		return origSize, created, writeErr
	}
	h.size += int64(n)
	h.unsyncedBytes += int64(n)
	if maxSeq > h.lastSeq {
		h.lastSeq = maxSeq
	}

	needSync := forceSync || h.unsyncedBytes >= deltaSyncByteBudget || time.Since(h.lastSyncAt) >= deltaSyncInterval
	if needSync {
		if syncErr := h.file.Sync(); syncErr != nil {
			if metrics != nil {
				metrics.FsyncErrors.Add(1)
			}
			_ = p.removeLocked(sessionID, false)
			return origSize, created, syncErr
		}
		if metrics != nil {
			metrics.Fsyncs.Add(1)
		}
		h.unsyncedBytes = 0
		h.lastSyncAt = time.Now()
	}
	if created {
		_ = syncDir(filepath.Dir(hotPath))
	}
	return origSize, created, nil
}

func (p *eventLogFDPool) closeSession(sessionID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	_ = p.removeLocked(sessionID, true)
	p.mu.Unlock()
}

func (p *eventLogFDPool) truncateRollback(sessionID, hotPath string, origSize int64, remove bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	_ = p.removeLocked(sessionID, false)
	p.mu.Unlock()
	if remove {
		_ = os.Remove(hotPath)
		return
	}
	if f, err := os.OpenFile(hotPath, os.O_WRONLY, 0o600); err == nil {
		_ = f.Truncate(origSize)
		_ = f.Sync()
		_ = f.Close()
	}
}

func (p *eventLogFDPool) closeAll() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var firstErr error
	ids := make([]string, len(p.lru))
	copy(ids, p.lru)
	for _, id := range ids {
		if err := p.removeLocked(id, true); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

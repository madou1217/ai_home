package chatruntime

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	eventLogSubdir    = "chat-events"
	maxCachedSessions = 32
	maxCachedBytes    = 64 * 1024 * 1024
	maxEventLineBytes = 32 * 1024 * 1024
	idleCompressAge   = 5 * time.Minute
	idleCompressEvery = 5 * time.Minute
)

var (
	safeEventFileRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,160}$`)
	turnBoundaryTypes = map[string]struct{}{
		"turn.queued":      {},
		"turn.started":     {},
		"turn.completed":   {},
		"turn.failed":      {},
		"turn.interrupted": {},
		"run.lost":         {},
	}
)

// EventLogDir 返回指定 AIH 数据目录下的会话事件 JSONL 目录。
func EventLogDir(aiHomeDir string) string {
	return filepath.Join(strings.TrimSpace(aiHomeDir), "run", eventLogSubdir)
}

// ReadSessionEventsFromDir 直接从 JSONL（或冷压缩 .jsonl.zst / .jsonl.gz）读取指定会话的事件列表。
func ReadSessionEventsFromDir(aiHomeDir, sessionID string) ([]EventEnvelope, error) {
	if strings.TrimSpace(aiHomeDir) == "" || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	return readSessionEventsFile(EventLogDir(aiHomeDir), sessionID)
}

// RemoveSessionEventLog 删除指定会话对应的 JSONL / 压缩日志、索引及临时文件。
func RemoveSessionEventLog(aiHomeDir, sessionID string) error {
	if strings.TrimSpace(aiHomeDir) == "" || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	dir := EventLogDir(aiHomeDir)
	base := eventLogFileBase(sessionID)
	var firstErr error
	for _, suffix := range eventLogAllFileSuffixes {
		if err := os.Remove(filepath.Join(dir, base+suffix)); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

var eventLogAllFileSuffixes = []string{
	eventLogExtHot,
	eventLogExtZstd,
	eventLogExtGzip,
	eventIdxExt,
	eventIdxExt + ".tmp",
	eventIdxExt + ".bak",
	".jsonl.tmp",
	".jsonl.bak",
	".jsonl.expand.tmp",
	".jsonl.zst.tmp",
	".jsonl.gz.tmp",
}

func eventLogFileBase(sessionID string) string {
	if safeEventFileRe.MatchString(sessionID) && !strings.Contains(sessionID, "..") {
		return sessionID
	}
	sum := sha256.Sum256([]byte(sessionID))
	return "sid-" + hex.EncodeToString(sum[:])
}

type cachedSessionEvents struct {
	events      []EventEnvelope
	byEventID   map[string]int
	approxBytes int64
}

func newCachedSessionEvents(events []EventEnvelope) *cachedSessionEvents {
	byID := make(map[string]int, len(events))
	var approx int64
	for i, ev := range events {
		if ev.EventID != "" {
			byID[ev.EventID] = i
		}
		approx += estimateEventBytes(ev)
	}
	return &cachedSessionEvents{
		events:      events,
		byEventID:   byID,
		approxBytes: approx,
	}
}

func estimateEventBytes(ev EventEnvelope) int64 {
	size := int64(192 + len(ev.EventID) + len(ev.SessionID) + len(ev.Type) + len(ev.TurnID) + len(ev.RunID) + len(ev.ItemID))
	if ev.Payload != nil {
		if raw, err := json.Marshal(ev.Payload); err == nil {
			size += int64(len(raw))
		}
	}
	return size
}

type txEventStage struct {
	appends  map[string][]EventEnvelope
	rewrites map[string][]EventEnvelope
	deletes  map[string]struct{}
}

type appendUndo struct {
	sessionID    string
	hotPath      string
	idxPath      string
	coldZstPath  string
	coldGzipPath string
	hadHot       bool
	hadColdZst   bool
	hadColdGzip  bool
	origSize     int64
	createdHot   bool
	idxOrigSize  int64
	idxCreated   bool
	idxWrote     bool
}

type rewriteUndo struct {
	sessionID    string
	hotPath      string
	idxPath      string
	coldZstPath  string
	coldGzipPath string
	backupPath   string
	idxBakPath   string
	tmpPath      string
	idxTmpPath   string
	hadHot       bool
	hadIdx       bool
	hadColdZst   bool
	hadColdGzip  bool
}

type txUndo struct {
	appends     []appendUndo
	rewrites    []rewriteUndo
	deletes     []string
	releaseLock func()
}

func (u *txUndo) unlock() {
	if u != nil && u.releaseLock != nil {
		fn := u.releaseLock
		u.releaseLock = nil
		fn()
	}
}

// EventLog 管理每会话独立 JSONL（热写 + .idx 二进制索引 + Zstd 冷压缩）、
// 跨进程文件锁、LRU 缓存与 SQLite 事务协同。锁顺序恒为 Database.mu -> EventLog.mu。
type EventLog struct {
	dir        string
	mu         sync.RWMutex
	cache      map[string]*cachedSessionEvents
	lru        []string
	cacheBytes int64
	tx         *txEventStage
	fdPool     *eventLogFDPool
	metrics    eventLogMetrics
}

func newEventLog(aiHomeDir string) *EventLog {
	return &EventLog{
		dir:    EventLogDir(aiHomeDir),
		cache:  make(map[string]*cachedSessionEvents),
		fdPool: newEventLogFDPool(),
	}
}

func (el *EventLog) Close() error {
	if el == nil {
		return nil
	}
	fdErr := el.fdPool.closeAll()
	el.mu.Lock()
	defer el.mu.Unlock()
	el.cache = make(map[string]*cachedSessionEvents)
	el.lru = nil
	el.cacheBytes = 0
	el.tx = nil
	return fdErr
}

func (el *EventLog) hotPath(sessionID string) string {
	return filepath.Join(el.dir, eventLogFileBase(sessionID)+eventLogExtHot)
}

func (el *EventLog) idxPath(sessionID string) string {
	return filepath.Join(el.dir, eventLogFileBase(sessionID)+eventIdxExt)
}

func (el *EventLog) coldZstPath(sessionID string) string {
	return filepath.Join(el.dir, eventLogFileBase(sessionID)+eventLogExtZstd)
}

func (el *EventLog) coldGzipPath(sessionID string) string {
	return filepath.Join(el.dir, eventLogFileBase(sessionID)+eventLogExtGzip)
}

func (el *EventLog) existingEventFilePath(sessionID string) string {
	for _, p := range []string{el.hotPath(sessionID), el.coldZstPath(sessionID), el.coldGzipPath(sessionID)} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func (el *EventLog) inTx() bool {
	if el == nil {
		return false
	}
	el.mu.RLock()
	active := el.tx != nil
	el.mu.RUnlock()
	return active
}

func (el *EventLog) sessionHasTxChanges(sessionID string) bool {
	el.mu.RLock()
	defer el.mu.RUnlock()
	if el.tx == nil {
		return false
	}
	if _, ok := el.tx.deletes[sessionID]; ok {
		return true
	}
	if _, ok := el.tx.rewrites[sessionID]; ok {
		return true
	}
	if len(el.tx.appends[sessionID]) > 0 {
		return true
	}
	return false
}

func (el *EventLog) beginTx() {
	if el == nil {
		return
	}
	el.mu.Lock()
	if el.tx != nil && (len(el.tx.appends) > 0 || len(el.tx.rewrites) > 0 || len(el.tx.deletes) > 0) {
		el.metrics.TxAnomalies.Add(1)
		log.Printf("[chatruntime][eventlog] beginTx replaced pending staged tx (appends=%d rewrites=%d deletes=%d)",
			len(el.tx.appends), len(el.tx.rewrites), len(el.tx.deletes))
	}
	el.tx = &txEventStage{
		appends:  make(map[string][]EventEnvelope),
		rewrites: make(map[string][]EventEnvelope),
		deletes:  make(map[string]struct{}),
	}
	el.mu.Unlock()
}

func (el *EventLog) stageAppend(env EventEnvelope) {
	if el == nil {
		return
	}
	el.mu.Lock()
	defer el.mu.Unlock()
	if el.tx == nil {
		el.metrics.TxAnomalies.Add(1)
		el.tx = &txEventStage{
			appends:  make(map[string][]EventEnvelope),
			rewrites: make(map[string][]EventEnvelope),
			deletes:  make(map[string]struct{}),
		}
	}
	delete(el.tx.deletes, env.SessionID)
	if rw, ok := el.tx.rewrites[env.SessionID]; ok {
		el.tx.rewrites[env.SessionID] = append(rw, env)
		return
	}
	el.tx.appends[env.SessionID] = append(el.tx.appends[env.SessionID], env)
}

func (el *EventLog) stageRewrite(sessionID string, events []EventEnvelope) {
	if el == nil {
		return
	}
	cp := make([]EventEnvelope, len(events))
	copy(cp, events)
	el.mu.Lock()
	defer el.mu.Unlock()
	if el.tx == nil {
		el.metrics.TxAnomalies.Add(1)
		el.tx = &txEventStage{
			appends:  make(map[string][]EventEnvelope),
			rewrites: make(map[string][]EventEnvelope),
			deletes:  make(map[string]struct{}),
		}
	}
	delete(el.tx.deletes, sessionID)
	delete(el.tx.appends, sessionID)
	el.tx.rewrites[sessionID] = cp
}

func (el *EventLog) stageDelete(sessionID string) {
	if el == nil {
		return
	}
	el.mu.Lock()
	defer el.mu.Unlock()
	if el.tx == nil {
		el.metrics.TxAnomalies.Add(1)
		el.tx = &txEventStage{
			appends:  make(map[string][]EventEnvelope),
			rewrites: make(map[string][]EventEnvelope),
			deletes:  make(map[string]struct{}),
		}
	}
	delete(el.tx.appends, sessionID)
	delete(el.tx.rewrites, sessionID)
	el.tx.deletes[sessionID] = struct{}{}
}

func (el *EventLog) stagePrunePrewarm(sessionID string, maxSeq int64) error {
	if el == nil || maxSeq <= 0 {
		return nil
	}
	events, err := el.readSession(sessionID, true)
	if err != nil {
		return err
	}
	pruned := false
	for _, ev := range events {
		if ev.Seq <= maxSeq && strings.HasPrefix(ev.Type, "runtime.prewarm.") {
			pruned = true
			break
		}
	}
	if !pruned {
		return nil
	}
	kept := make([]EventEnvelope, 0, len(events))
	for _, ev := range events {
		if ev.Seq <= maxSeq && strings.HasPrefix(ev.Type, "runtime.prewarm.") {
			continue
		}
		kept = append(kept, ev)
	}
	el.stageRewrite(sessionID, kept)
	return nil
}

func (el *EventLog) flushTx() (*txUndo, error) {
	if el == nil {
		return nil, nil
	}
	el.mu.Lock()
	stage := el.tx
	el.mu.Unlock()
	if stage == nil || (len(stage.appends) == 0 && len(stage.rewrites) == 0 && len(stage.deletes) == 0) {
		return nil, nil
	}
	undo := &txUndo{}
	if len(stage.appends) > 0 || len(stage.rewrites) > 0 {
		if err := os.MkdirAll(el.dir, 0o700); err != nil {
			return undo, err
		}
	}
	// Hold cross-process exclusive write lock from flush through commitTx / abortTx.
	releaseLock, lockErr := acquireEventLogWriteLock(el.dir, sqliteBusyTimeoutMS*time.Millisecond, &el.metrics)
	if lockErr != nil {
		return undo, lockErr
	}
	undo.releaseLock = releaseLock

	for sid, events := range stage.rewrites {
		u, err := el.flushRewrite(sid, events)
		undo.rewrites = append(undo.rewrites, u)
		if err != nil {
			el.abortTx(undo)
			return nil, err
		}
	}
	for sid, events := range stage.appends {
		u, err := el.flushAppend(sid, events)
		undo.appends = append(undo.appends, u)
		if err != nil {
			el.abortTx(undo)
			return nil, err
		}
	}
	for sid := range stage.deletes {
		undo.deletes = append(undo.deletes, sid)
	}
	return undo, nil
}

func (el *EventLog) flushRewrite(sessionID string, events []EventEnvelope) (rewriteUndo, error) {
	hot := el.hotPath(sessionID)
	idx := el.idxPath(sessionID)
	coldZst := el.coldZstPath(sessionID)
	coldGzip := el.coldGzipPath(sessionID)
	tmp := hot + ".tmp"
	bak := hot + ".bak"
	idxTmp := idx + ".tmp"
	idxBak := idx + ".bak"
	u := rewriteUndo{
		sessionID:    sessionID,
		hotPath:      hot,
		idxPath:      idx,
		coldZstPath:  coldZst,
		coldGzipPath: coldGzip,
		backupPath:   bak,
		idxBakPath:   idxBak,
		tmpPath:      tmp,
		idxTmpPath:   idxTmp,
	}
	if _, err := os.Stat(coldZst); err == nil {
		u.hadColdZst = true
	}
	if _, err := os.Stat(coldGzip); err == nil {
		u.hadColdGzip = true
	}
	el.fdPool.closeSession(sessionID)
	_, entries, err := writeEventsJSONLFile(tmp, events)
	if err != nil {
		return u, err
	}
	if err := writeIndexFile(idxTmp, entries); err != nil {
		return u, err
	}
	if _, err := os.Stat(hot); err == nil {
		u.hadHot = true
		if err := os.Rename(hot, bak); err != nil {
			return u, err
		}
	}
	if _, err := os.Stat(idx); err == nil {
		u.hadIdx = true
		if err := os.Rename(idx, idxBak); err != nil {
			return u, err
		}
	}
	if err := os.Rename(tmp, hot); err != nil {
		return u, err
	}
	if err := os.Rename(idxTmp, idx); err != nil {
		return u, err
	}
	_ = syncDir(el.dir)
	return u, nil
}

func (el *EventLog) flushAppend(sessionID string, events []EventEnvelope) (appendUndo, error) {
	hot := el.hotPath(sessionID)
	idx := el.idxPath(sessionID)
	coldZst := el.coldZstPath(sessionID)
	coldGzip := el.coldGzipPath(sessionID)
	u := appendUndo{
		sessionID:    sessionID,
		hotPath:      hot,
		idxPath:      idx,
		coldZstPath:  coldZst,
		coldGzipPath: coldGzip,
	}
	if _, err := os.Stat(coldZst); err == nil {
		u.hadColdZst = true
	}
	if _, err := os.Stat(coldGzip); err == nil {
		u.hadColdGzip = true
	}

	firstSeq := events[0].Seq
	if info, err := os.Stat(hot); err == nil {
		u.hadHot = true
		u.origSize = info.Size()
		// Fast O(1) fence check via open handle or sidecar index tail before falling back to prefix scan.
		el.ensurePreAppendFence(sessionID, hot, idx, info.Size(), firstSeq-1)
		if updatedInfo, sErr := os.Stat(hot); sErr == nil {
			u.origSize = updatedInfo.Size()
		}
	} else if u.hadColdZst || u.hadColdGzip {
		coldSrc := coldZst
		if !u.hadColdZst {
			coldSrc = coldGzip
		}
		el.fdPool.closeSession(sessionID)
		expandedSize, expandedIdx, err := decompressArchiveToFile(coldSrc, hot)
		if err != nil {
			return u, err
		}
		u.createdHot = true
		u.origSize = expandedSize
		_ = writeIndexFile(idx, expandedIdx)
		u.idxCreated = true
	} else {
		u.createdHot = true
	}

	var buf bytes.Buffer
	idxEntries := make([]eventIdxEntry, 0, len(events))
	offset := u.origSize
	forceSync := false
	var maxSeq int64
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			return u, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
		lineLen := int64(len(line) + 1)
		idxEntries = append(idxEntries, buildIdxEntry(ev, offset, uint32(lineLen)))
		offset += lineLen
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
		if eventRequiresDurableSync(ev.Type) {
			forceSync = true
		}
	}

	origSize, created, err := el.fdPool.appendAndSync(sessionID, hot, buf.Bytes(), maxSeq, forceSync, &el.metrics)
	if err != nil {
		return u, err
	}
	if !u.createdHot {
		u.origSize = origSize
		u.createdHot = created
	}
	el.metrics.Appends.Add(int64(len(events)))

	idxOrigSize, idxCreated, idxErr := appendIndexFile(idx, idxEntries, forceSync)
	if idxErr == nil {
		u.idxWrote = true
		u.idxOrigSize = idxOrigSize
		u.idxCreated = u.idxCreated || idxCreated
	}
	return u, nil
}

func (el *EventLog) ensurePreAppendFence(sessionID, hot, idx string, fileSize, maxAllowedSeq int64) {
	if fileSize == 0 || maxAllowedSeq < 0 {
		return
	}
	// Check pooled handle fast path (O(1) memory check).
	el.fdPool.mu.Lock()
	h, ok := el.fdPool.handles[sessionID]
	if ok && h.path == hot && h.size == fileSize && h.lastSeq > 0 && h.lastSeq <= maxAllowedSeq {
		el.fdPool.mu.Unlock()
		return
	}
	el.fdPool.mu.Unlock()

	// Check valid sidecar index tail (O(1) end check).
	if entries, idxOK := readIndexFileRaw(idx); idxOK {
		var indexedEnd int64
		var lastSeq int64
		if len(entries) > 0 {
			last := entries[len(entries)-1]
			indexedEnd = last.offset + int64(last.length)
			lastSeq = last.seq
		}
		if indexedEnd == fileSize && lastSeq <= maxAllowedSeq {
			return
		}
	}

	// Slow path (cold open or mismatch): verify valid prefix and truncate ghost/corrupt tail.
	validBytes, _, _, hadCorrupt, hadGhost, err := scanValidJSONLPrefix(hot, maxAllowedSeq)
	if err != nil || (!hadCorrupt && !hadGhost) {
		return
	}
	el.fdPool.truncateRollback(sessionID, hot, validBytes, false)
	_ = os.Remove(idx)
	el.metrics.StartupRepairedTails.Add(1)
	log.Printf("[chatruntime][eventlog] pre-append fence repaired session=%s validBytes=%d maxAllowedSeq=%d corrupt=%v ghost=%v",
		sessionID, validBytes, maxAllowedSeq, hadCorrupt, hadGhost)
}

func (el *EventLog) commitTx(undo *txUndo) {
	if el == nil {
		return
	}
	el.mu.Lock()
	stage := el.tx
	el.tx = nil
	if stage != nil {
		for sid, events := range stage.rewrites {
			el.putCacheLocked(sid, events)
		}
		for sid, added := range stage.appends {
			if entry, ok := el.cache[sid]; ok {
				merged := make([]EventEnvelope, len(entry.events)+len(added))
				copy(merged, entry.events)
				copy(merged[len(entry.events):], added)
				el.putCacheLocked(sid, merged)
			}
		}
		for sid := range stage.deletes {
			el.evictCacheLocked(sid)
		}
	}
	el.mu.Unlock()

	if undo != nil {
		for _, u := range undo.rewrites {
			if u.hadHot {
				_ = os.Remove(u.backupPath)
			}
			if u.hadIdx {
				_ = os.Remove(u.idxBakPath)
			}
			if u.hadColdZst {
				_ = os.Remove(u.coldZstPath)
			}
			if u.hadColdGzip {
				_ = os.Remove(u.coldGzipPath)
			}
		}
		for _, u := range undo.appends {
			if u.hadColdZst {
				_ = os.Remove(u.coldZstPath)
			}
			if u.hadColdGzip {
				_ = os.Remove(u.coldGzipPath)
			}
		}
		for _, sid := range undo.deletes {
			el.fdPool.closeSession(sid)
			_ = el.removeFiles(sid)
		}
		undo.unlock()
	}
}

func (el *EventLog) abortTx(undo *txUndo) {
	if el == nil {
		return
	}
	el.mu.Lock()
	el.tx = nil
	el.mu.Unlock()

	if undo == nil {
		return
	}
	for _, u := range undo.appends {
		el.fdPool.truncateRollback(u.sessionID, u.hotPath, u.origSize, u.createdHot)
		if u.idxCreated {
			_ = os.Remove(u.idxPath)
		} else if u.idxWrote {
			_ = os.Truncate(u.idxPath, u.idxOrigSize)
		}
	}
	for _, u := range undo.rewrites {
		el.fdPool.closeSession(u.sessionID)
		if u.hadHot {
			_ = os.Rename(u.backupPath, u.hotPath)
		} else {
			_ = os.Remove(u.hotPath)
		}
		if u.hadIdx {
			_ = os.Rename(u.idxBakPath, u.idxPath)
		} else {
			_ = os.Remove(u.idxPath)
		}
		_ = os.Remove(u.tmpPath)
		_ = os.Remove(u.idxTmpPath)
	}
	undo.unlock()
}

func (el *EventLog) removeFiles(sessionID string) error {
	base := eventLogFileBase(sessionID)
	var firstErr error
	for _, suffix := range eventLogAllFileSuffixes {
		if err := os.Remove(filepath.Join(el.dir, base+suffix)); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (el *EventLog) readSession(sessionID string, includeTx bool) ([]EventEnvelope, error) {
	if el == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	el.mu.RLock()
	if includeTx && el.tx != nil {
		if _, deleted := el.tx.deletes[sessionID]; deleted {
			el.mu.RUnlock()
			return nil, nil
		}
		if rw, ok := el.tx.rewrites[sessionID]; ok {
			out := make([]EventEnvelope, len(rw))
			copy(out, rw)
			el.mu.RUnlock()
			return out, nil
		}
		pending := el.tx.appends[sessionID]
		if entry, ok := el.cache[sessionID]; ok {
			el.metrics.CacheHits.Add(1)
			out := make([]EventEnvelope, len(entry.events)+len(pending))
			copy(out, entry.events)
			copy(out[len(entry.events):], pending)
			el.mu.RUnlock()
			return out, nil
		}
		pendingCopy := make([]EventEnvelope, len(pending))
		copy(pendingCopy, pending)
		el.mu.RUnlock()
		el.metrics.CacheMisses.Add(1)
		loaded, err := el.loadAndCache(sessionID)
		if err != nil {
			return nil, err
		}
		if len(pendingCopy) == 0 {
			return loaded, nil
		}
		out := make([]EventEnvelope, len(loaded)+len(pendingCopy))
		copy(out, loaded)
		copy(out[len(loaded):], pendingCopy)
		return out, nil
	}
	if entry, ok := el.cache[sessionID]; ok {
		el.metrics.CacheHits.Add(1)
		out := entry.events
		el.mu.RUnlock()
		el.touchLRU(sessionID)
		return out, nil
	}
	el.mu.RUnlock()
	el.metrics.CacheMisses.Add(1)
	return el.loadAndCache(sessionID)
}

func (el *EventLog) cachedEvents(sessionID string) ([]EventEnvelope, bool) {
	el.mu.RLock()
	entry, ok := el.cache[sessionID]
	if !ok {
		el.mu.RUnlock()
		return nil, false
	}
	out := entry.events
	el.mu.RUnlock()
	el.metrics.CacheHits.Add(1)
	el.touchLRU(sessionID)
	return out, true
}

func (el *EventLog) hotIndexIfAvailable(sessionID string) (string, []eventIdxEntry, bool) {
	hot := el.hotPath(sessionID)
	if _, err := os.Stat(hot); err != nil {
		return "", nil, false
	}
	entries, err := loadOrRebuildIndex(hot, el.idxPath(sessionID), &el.metrics)
	if err != nil {
		return "", nil, false
	}
	return hot, entries, true
}

func (el *EventLog) readBounds(sessionID string) (EventBounds, error) {
	if el == nil || strings.TrimSpace(sessionID) == "" {
		return EventBounds{}, nil
	}
	if cached, ok := el.cachedEvents(sessionID); ok {
		var out EventBounds
		out.Count = int64(len(cached))
		if len(cached) > 0 {
			first := cached[0].Seq
			out.FirstSeq = &first
			out.LastSeq = cached[len(cached)-1].Seq
		}
		return out, nil
	}
	if _, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
		return indexedReadBounds(entries), nil
	}
	events, err := el.readSession(sessionID, false)
	if err != nil {
		return EventBounds{}, err
	}
	var out EventBounds
	out.Count = int64(len(events))
	if len(events) > 0 {
		first := events[0].Seq
		out.FirstSeq = &first
		out.LastSeq = events[len(events)-1].Seq
	}
	return out, nil
}

func (el *EventLog) readRange(sessionID string, after int64, through *int64, limit int) ([]EventEnvelope, error) {
	if el == nil || strings.TrimSpace(sessionID) == "" || limit <= 0 {
		return []EventEnvelope{}, nil
	}
	hasThrough := through != nil && *through >= 0
	if cached, ok := el.cachedEvents(sessionID); ok {
		out := make([]EventEnvelope, 0, min(limit, len(cached)))
		for _, ev := range cached {
			if ev.Seq <= after {
				continue
			}
			if hasThrough && ev.Seq > *through {
				break
			}
			out = append(out, ev)
			if len(out) >= limit {
				break
			}
		}
		return out, nil
	}
	if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
		return indexedReadRange(hot, entries, after, through, limit)
	}
	events, err := el.readSession(sessionID, false)
	if err != nil {
		return nil, err
	}
	out := make([]EventEnvelope, 0, min(limit, len(events)))
	for _, ev := range events {
		if ev.Seq <= after {
			continue
		}
		if hasThrough && ev.Seq > *through {
			break
		}
		out = append(out, ev)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (el *EventLog) loadAndCache(sessionID string) ([]EventEnvelope, error) {
	events, err := readSessionEventsFile(el.dir, sessionID)
	if err != nil {
		return nil, err
	}
	el.mu.Lock()
	el.putCacheLocked(sessionID, events)
	el.mu.Unlock()
	return events, nil
}

func (el *EventLog) touchLRU(sessionID string) {
	el.mu.Lock()
	defer el.mu.Unlock()
	if _, ok := el.cache[sessionID]; !ok {
		return
	}
	el.moveLRUTailLocked(sessionID)
}

func (el *EventLog) moveLRUTailLocked(sessionID string) {
	for i, id := range el.lru {
		if id == sessionID {
			el.lru = append(el.lru[:i], el.lru[i+1:]...)
			break
		}
	}
	el.lru = append(el.lru, sessionID)
}

func (el *EventLog) evictCacheLocked(sessionID string) {
	entry, ok := el.cache[sessionID]
	if !ok {
		return
	}
	el.cacheBytes -= entry.approxBytes
	delete(el.cache, sessionID)
	for i, id := range el.lru {
		if id == sessionID {
			el.lru = append(el.lru[:i], el.lru[i+1:]...)
			break
		}
	}
}

func (el *EventLog) putCacheLocked(sessionID string, events []EventEnvelope) {
	el.evictCacheLocked(sessionID)
	entry := newCachedSessionEvents(events)
	if entry.approxBytes > maxCachedBytes {
		return
	}
	el.cache[sessionID] = entry
	el.cacheBytes += entry.approxBytes
	el.lru = append(el.lru, sessionID)
	for len(el.lru) > maxCachedSessions || (el.cacheBytes > maxCachedBytes && len(el.lru) > 1) {
		el.evictCacheLocked(el.lru[0])
	}
}

func (el *EventLog) findEventOwner(currentSessionID, eventID string, includeTx bool) (string, error) {
	owners, err := el.findEventOwners(currentSessionID, []string{eventID}, includeTx)
	if err != nil {
		return "", err
	}
	return owners[eventID], nil
}

// findEventOwners resolves owners for a batch of candidate IDs in one pass per
// source instead of rescanning every on-disk archive once per imported event.
// Callers should prefer invoking it before opening a SQLite write transaction.
func (el *EventLog) findEventOwners(currentSessionID string, eventIDs []string, includeTx bool) (map[string]string, error) {
	found := make(map[string]string)
	if el == nil {
		return found, nil
	}
	remaining := make(map[string]bool)
	for _, id := range eventIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			remaining[id] = true
		}
	}
	if len(remaining) == 0 {
		return found, nil
	}
	record := func(sid, id string) {
		if remaining[id] {
			found[id] = sid
			delete(remaining, id)
		}
	}

	events, err := el.readSession(currentSessionID, includeTx)
	if err != nil {
		return nil, err
	}
	for _, ev := range events {
		if remaining[ev.EventID] {
			record(currentSessionID, ev.EventID)
		}
	}
	if len(remaining) == 0 {
		return found, nil
	}

	checked := map[string]bool{currentSessionID: true}
	el.mu.RLock()
	if includeTx && el.tx != nil {
		for sid, list := range el.tx.rewrites {
			if checked[sid] {
				continue
			}
			checked[sid] = true
			for _, ev := range list {
				if remaining[ev.EventID] {
					record(sid, ev.EventID)
				}
			}
		}
		for sid, list := range el.tx.appends {
			for _, ev := range list {
				if remaining[ev.EventID] {
					record(sid, ev.EventID)
				}
			}
		}
	}
	for sid, entry := range el.cache {
		if checked[sid] {
			continue
		}
		checked[sid] = true
		for id := range remaining {
			if _, ok := entry.byEventID[id]; ok {
				record(sid, id)
			}
		}
	}
	el.mu.RUnlock()
	if len(remaining) == 0 {
		return found, nil
	}

	entries, err := os.ReadDir(el.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return found, nil
		}
		return nil, err
	}
	checkedBases := make(map[string]bool, len(checked))
	for sid := range checked {
		checkedBases[eventLogFileBase(sid)] = true
	}
	for _, e := range entries {
		if len(remaining) == 0 {
			break
		}
		if e.IsDir() {
			continue
		}
		base, ok := stripEventLogSuffix(e.Name())
		if !ok || checkedBases[base] {
			continue
		}
		checkedBases[base] = true
		hits, scanErr := scanFileForEventIDs(filepath.Join(el.dir, e.Name()), remaining)
		if scanErr != nil {
			continue
		}
		for id, owner := range hits {
			if owner != "" && remaining[id] {
				found[id] = owner
				delete(remaining, id)
			}
		}
	}
	return found, nil
}

func (el *EventLog) lastTurnBoundary(sessionID string, includeTx bool) (*EventEnvelope, error) {
	if !includeTx || !el.sessionHasTxChanges(sessionID) {
		if cached, ok := el.cachedEvents(sessionID); ok {
			for i := len(cached) - 1; i >= 0; i-- {
				if _, match := turnBoundaryTypes[cached[i].Type]; match {
					ev := cached[i]
					return &ev, nil
				}
			}
			return nil, nil
		}
		if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
			return indexedLastMatching(hot, entries, idxFlagTurnBoundary, nil)
		}
	}
	events, err := el.readSession(sessionID, includeTx)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		if _, ok := turnBoundaryTypes[events[i].Type]; ok {
			ev := events[i]
			return &ev, nil
		}
	}
	return nil, nil
}

func (el *EventLog) lastTurnBoundaryFailed(sessionID string) bool {
	ev, err := el.lastTurnBoundary(sessionID, false)
	if err != nil || ev == nil {
		return false
	}
	return (ev.Type == "turn.failed" || ev.Type == "run.lost") && strings.TrimSpace(ev.TurnID) != ""
}

func (el *EventLog) firstTurnQueued(sessionID, turnID string, includeTx bool) (*EventEnvelope, error) {
	if !includeTx || !el.sessionHasTxChanges(sessionID) {
		if cached, ok := el.cachedEvents(sessionID); ok {
			for _, ev := range cached {
				if ev.Type == "turn.queued" && ev.TurnID == turnID {
					cp := ev
					return &cp, nil
				}
			}
			return nil, nil
		}
		if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
			return indexedFirstMatching(hot, entries, idxFlagTurnQueued, func(ev EventEnvelope) bool {
				return ev.TurnID == turnID
			})
		}
	}
	events, err := el.readSession(sessionID, includeTx)
	if err != nil {
		return nil, err
	}
	for _, ev := range events {
		if ev.Type == "turn.queued" && ev.TurnID == turnID {
			cp := ev
			return &cp, nil
		}
	}
	return nil, nil
}

func (el *EventLog) latestTimelineEventForItem(sessionID, itemID string, includeTx bool) (*EventEnvelope, error) {
	if !includeTx || !el.sessionHasTxChanges(sessionID) {
		if cached, ok := el.cachedEvents(sessionID); ok {
			for i := len(cached) - 1; i >= 0; i-- {
				ev := cached[i]
				if ev.ItemID == itemID && strings.HasPrefix(ev.Type, "timeline.item.") {
					cp := ev
					return &cp, nil
				}
			}
			return nil, nil
		}
		if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
			return indexedLatestItemEvent(hot, entries, itemID, idxFlagTimelineItem)
		}
	}
	events, err := el.readSession(sessionID, includeTx)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.ItemID == itemID && strings.HasPrefix(ev.Type, "timeline.item.") {
			cp := ev
			return &cp, nil
		}
	}
	return nil, nil
}

func (el *EventLog) latestFullTimelineEventForItem(sessionID, itemID string, includeTx bool) (*EventEnvelope, error) {
	if !includeTx || !el.sessionHasTxChanges(sessionID) {
		if cached, ok := el.cachedEvents(sessionID); ok {
			for i := len(cached) - 1; i >= 0; i-- {
				ev := cached[i]
				if ev.ItemID == itemID && (ev.Type == "timeline.item.started" || ev.Type == "timeline.item.updated" || ev.Type == "timeline.item.completed") {
					cp := ev
					return &cp, nil
				}
			}
			return nil, nil
		}
		if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
			return indexedLatestItemEvent(hot, entries, itemID, idxFlagTimelineFull)
		}
	}
	events, err := el.readSession(sessionID, includeTx)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.ItemID == itemID && (ev.Type == "timeline.item.started" || ev.Type == "timeline.item.updated" || ev.Type == "timeline.item.completed") {
			cp := ev
			return &cp, nil
		}
	}
	return nil, nil
}

func (el *EventLog) previousUsageTotals(sessionID, excludeTurnID string, includeTx bool) (map[string]any, error) {
	if !includeTx || !el.sessionHasTxChanges(sessionID) {
		if cached, ok := el.cachedEvents(sessionID); ok {
			for i := len(cached) - 1; i >= 0; i-- {
				ev := cached[i]
				if ev.Type == "turn.metrics.updated" && ev.TurnID != excludeTurnID {
					return CloneMap(mapOrNil(ev.Payload["totals"])), nil
				}
			}
			return map[string]any{}, nil
		}
		if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
			ev, err := indexedLastMatching(hot, entries, idxFlagTurnMetrics, func(ev EventEnvelope) bool {
				return ev.TurnID != excludeTurnID
			})
			if err != nil {
				return nil, err
			}
			if ev == nil {
				return map[string]any{}, nil
			}
			return CloneMap(mapOrNil(ev.Payload["totals"])), nil
		}
	}
	events, err := el.readSession(sessionID, includeTx)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Type == "turn.metrics.updated" && ev.TurnID != excludeTurnID {
			return CloneMap(mapOrNil(ev.Payload["totals"])), nil
		}
	}
	return map[string]any{}, nil
}

func readSessionEventsFile(dir, sessionID string) ([]EventEnvelope, error) {
	base := eventLogFileBase(sessionID)
	for _, ext := range []string{eventLogExtHot, eventLogExtZstd, eventLogExtGzip} {
		path := filepath.Join(dir, base+ext)
		if _, err := os.Stat(path); err == nil {
			return readJSONLFromPath(path)
		}
	}
	return []EventEnvelope{}, nil
}

func peekSessionID(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 8*1024)
	line, err := br.ReadBytes('\n')
	if len(bytes.TrimSpace(line)) == 0 {
		return "", err
	}
	var head struct {
		SessionID string `json:"sessionId"`
	}
	if uErr := json.Unmarshal(bytes.TrimSpace(line), &head); uErr != nil {
		return "", uErr
	}
	return head.SessionID, nil
}

func scanFileForEventID(path, targetEventID string) (string, error) {
	hits, err := scanFileForEventIDs(path, map[string]bool{targetEventID: true})
	if err != nil {
		return "", err
	}
	return hits[targetEventID], nil
}

func scanFileForEventIDs(path string, targets map[string]bool) (map[string]string, error) {
	found := make(map[string]string)
	if len(targets) == 0 {
		return found, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, closeCodec, err := openDecodedReader(f, detectCodecFromPath(path))
	if err != nil {
		return nil, err
	}
	defer closeCodec()
	prefix := []byte(`"eventId":"`)
	br := bufio.NewReaderSize(r, 64*1024)
	remaining := make(map[string]bool, len(targets))
	for id := range targets {
		if id != "" {
			remaining[id] = true
		}
	}
	for len(remaining) > 0 {
		line, readErr := br.ReadBytes('\n')
		idx := bytes.Index(line, prefix)
		if idx >= 0 {
			rest := line[idx+len(prefix):]
			end := bytes.IndexByte(rest, '"')
			if end > 0 && remaining[string(rest[:end])] {
				var head struct {
					EventID   string `json:"eventId"`
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal(bytes.TrimSpace(line), &head) == nil && remaining[head.EventID] {
					found[head.EventID] = head.SessionID
					delete(remaining, head.EventID)
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	return found, nil
}

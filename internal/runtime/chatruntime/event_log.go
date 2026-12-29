package chatruntime

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// ReadSessionEventsFromDir 直接从 JSONL（或冷压缩 .jsonl.gz）读取指定会话的事件列表。
func ReadSessionEventsFromDir(aiHomeDir, sessionID string) ([]EventEnvelope, error) {
	if strings.TrimSpace(aiHomeDir) == "" || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	return readSessionEventsFile(EventLogDir(aiHomeDir), sessionID)
}

// RemoveSessionEventLog 删除指定会话对应的 JSONL / 压缩日志及临时文件。
func RemoveSessionEventLog(aiHomeDir, sessionID string) error {
	if strings.TrimSpace(aiHomeDir) == "" || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	dir := EventLogDir(aiHomeDir)
	base := eventLogFileBase(sessionID)
	var firstErr error
	for _, suffix := range []string{".jsonl", ".jsonl.gz", ".jsonl.tmp", ".jsonl.bak", ".jsonl.gz.tmp"} {
		if err := os.Remove(filepath.Join(dir, base+suffix)); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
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
	hotPath    string
	coldPath   string
	hadHot     bool
	hadCold    bool
	origSize   int64
	createdHot bool
}

type rewriteUndo struct {
	hotPath    string
	coldPath   string
	backupPath string
	tmpPath    string
	hadHot     bool
	hadCold    bool
}

type txUndo struct {
	appends  []appendUndo
	rewrites []rewriteUndo
	deletes  []string
}

// EventLog 管理每会话独立 JSONL（及冷压缩 .jsonl.gz）事件存储、LRU 缓存与事务暂存。
// 锁顺序恒为 Database.mu -> EventLog.mu。
type EventLog struct {
	dir        string
	mu         sync.RWMutex
	cache      map[string]*cachedSessionEvents
	lru        []string
	cacheBytes int64
	tx         *txEventStage
}

func newEventLog(aiHomeDir string) *EventLog {
	return &EventLog{
		dir:   EventLogDir(aiHomeDir),
		cache: make(map[string]*cachedSessionEvents),
	}
}

func (el *EventLog) Close() error {
	if el == nil {
		return nil
	}
	el.mu.Lock()
	defer el.mu.Unlock()
	el.cache = make(map[string]*cachedSessionEvents)
	el.lru = nil
	el.cacheBytes = 0
	el.tx = nil
	return nil
}

func (el *EventLog) hotPath(sessionID string) string {
	return filepath.Join(el.dir, eventLogFileBase(sessionID)+".jsonl")
}

func (el *EventLog) coldPath(sessionID string) string {
	return filepath.Join(el.dir, eventLogFileBase(sessionID)+".jsonl.gz")
}

func (el *EventLog) beginTx() {
	if el == nil {
		return
	}
	el.mu.Lock()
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

func (el *EventLog) hasPendingChanges() bool {
	if el == nil {
		return false
	}
	el.mu.RLock()
	defer el.mu.RUnlock()
	if el.tx == nil {
		return false
	}
	return len(el.tx.appends) > 0 || len(el.tx.rewrites) > 0 || len(el.tx.deletes) > 0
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
	cold := el.coldPath(sessionID)
	tmp := hot + ".tmp"
	bak := hot + ".bak"
	u := rewriteUndo{hotPath: hot, coldPath: cold, backupPath: bak, tmpPath: tmp}
	if _, err := os.Stat(cold); err == nil {
		u.hadCold = true
	}
	if err := writeEventsJSONLFile(tmp, events); err != nil {
		return u, err
	}
	if _, err := os.Stat(hot); err == nil {
		u.hadHot = true
		if err := os.Rename(hot, bak); err != nil {
			return u, err
		}
	}
	if err := os.Rename(tmp, hot); err != nil {
		return u, err
	}
	return u, nil
}

func (el *EventLog) flushAppend(sessionID string, events []EventEnvelope) (appendUndo, error) {
	hot := el.hotPath(sessionID)
	cold := el.coldPath(sessionID)
	u := appendUndo{hotPath: hot, coldPath: cold}
	if info, err := os.Stat(hot); err == nil {
		u.hadHot = true
		u.origSize = info.Size()
		if _, cerr := os.Stat(cold); cerr == nil {
			u.hadCold = true
		}
	} else if _, cerr := os.Stat(cold); cerr == nil {
		u.hadCold = true
		// Decompress cold archive to hot file first; keep .gz intact until commitTx succeeds.
		if err := decompressGzipToFile(cold, hot); err != nil {
			return u, err
		}
		u.createdHot = true
	} else {
		u.createdHot = true
	}
	var buf bytes.Buffer
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			return u, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	f, err := os.OpenFile(hot, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return u, err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return u, err
	}
	if err := f.Close(); err != nil {
		return u, err
	}
	return u, nil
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
			if u.hadCold {
				_ = os.Remove(u.coldPath)
			}
		}
		for _, u := range undo.appends {
			if u.hadCold {
				_ = os.Remove(u.coldPath)
			}
		}
		for _, sid := range undo.deletes {
			_ = el.removeFiles(sid)
		}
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
		if u.createdHot {
			_ = os.Remove(u.hotPath)
		} else if u.hadHot {
			_ = os.Truncate(u.hotPath, u.origSize)
		}
	}
	for _, u := range undo.rewrites {
		if u.hadHot {
			_ = os.Rename(u.backupPath, u.hotPath)
		} else {
			_ = os.Remove(u.hotPath)
		}
		_ = os.Remove(u.tmpPath)
	}
}

func (el *EventLog) removeFiles(sessionID string) error {
	base := eventLogFileBase(sessionID)
	var firstErr error
	for _, suffix := range []string{".jsonl", ".jsonl.gz", ".jsonl.tmp", ".jsonl.bak", ".jsonl.gz.tmp"} {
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
			out := make([]EventEnvelope, len(entry.events)+len(pending))
			copy(out, entry.events)
			copy(out[len(entry.events):], pending)
			el.mu.RUnlock()
			return out, nil
		}
		pendingCopy := make([]EventEnvelope, len(pending))
		copy(pendingCopy, pending)
		el.mu.RUnlock()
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
		out := entry.events
		el.mu.RUnlock()
		el.touchLRU(sessionID)
		return out, nil
	}
	el.mu.RUnlock()
	return el.loadAndCache(sessionID)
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
		oldest := el.lru[0]
		el.evictCacheLocked(oldest)
	}
}

func (el *EventLog) findEventOwner(currentSessionID, eventID string, includeTx bool) (string, error) {
	if el == nil || eventID == "" {
		return "", nil
	}
	// 1. Check current session first (O(1) when cached or staged).
	events, err := el.readSession(currentSessionID, includeTx)
	if err != nil {
		return "", err
	}
	for _, ev := range events {
		if ev.EventID == eventID {
			return currentSessionID, nil
		}
	}
	// 2. Check staged tx and other cached sessions.
	checked := map[string]bool{currentSessionID: true}
	el.mu.RLock()
	if includeTx && el.tx != nil {
		for sid, list := range el.tx.rewrites {
			if checked[sid] {
				continue
			}
			checked[sid] = true
			for _, ev := range list {
				if ev.EventID == eventID {
					el.mu.RUnlock()
					return sid, nil
				}
			}
		}
		for sid, list := range el.tx.appends {
			for _, ev := range list {
				if ev.EventID == eventID {
					el.mu.RUnlock()
					return sid, nil
				}
			}
		}
	}
	for sid, entry := range el.cache {
		if checked[sid] {
			continue
		}
		checked[sid] = true
		if _, found := entry.byEventID[eventID]; found {
			el.mu.RUnlock()
			return sid, nil
		}
	}
	el.mu.RUnlock()

	// 3. Fallback scan of uncached session files on disk.
	entries, err := os.ReadDir(el.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	checkedBases := make(map[string]bool, len(checked))
	for sid := range checked {
		checkedBases[eventLogFileBase(sid)] = true
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base, ok := stripEventLogSuffix(e.Name())
		if !ok || checkedBases[base] {
			continue
		}
		checkedBases[base] = true
		owner, err := scanFileForEventID(filepath.Join(el.dir, e.Name()), eventID)
		if err == nil && owner != "" {
			return owner, nil
		}
	}
	return "", nil
}

func (el *EventLog) lastTurnBoundary(sessionID string, includeTx bool) (*EventEnvelope, error) {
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

// compactAndCompressIdle 对已静置的会话 JSONL 执行瘦身（非需求阶段裁剪已被 completed 覆盖的 delta）与冷 gzip 压缩。
func (el *EventLog) compactAndCompressIdle(ctx context.Context, db *Database, idleAge time.Duration) {
	if el == nil || db == nil {
		return
	}
	entries, err := os.ReadDir(el.dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-idleAge)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		hot := filepath.Join(el.dir, entry.Name())
		sessionID := strings.TrimSuffix(entry.Name(), ".jsonl")
		if strings.HasPrefix(sessionID, "sid-") {
			if detected, derr := peekSessionID(hot); derr == nil && detected != "" {
				sessionID = detected
			}
		}
		el.compactOneIdleSession(ctx, db, sessionID, hot, idleAge)
	}
}

func (el *EventLog) compactOneIdleSession(ctx context.Context, db *Database, sessionID, hot string, idleAge time.Duration) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed || db.reserved || db.sqlDB == nil {
		return
	}
	sess, err := scanSessionRow(querySessionByID(ctx, db.sqlDB, sessionID))
	if err != nil || sess == nil {
		return
	}
	if (sess.State != "idle" && sess.State != "closed") || sess.UpdatedAt > db.clock()-idleAge.Milliseconds() {
		return
	}
	info, err := os.Stat(hot)
	if err != nil || time.Since(info.ModTime()) < idleAge {
		return
	}
	events, err := readJSONLFromPath(hot, false)
	if err != nil {
		return
	}
	if !stageOwnedSession(sess) {
		events = stripSupersededDeltasAndCompact(events)
	}
	cold := el.coldPath(sessionID)
	tmp := cold + ".tmp"
	if err := writeEventsJSONLGzipFile(tmp, events); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, cold); err != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = os.Remove(hot)
	el.mu.Lock()
	el.evictCacheLocked(sessionID)
	el.mu.Unlock()
}

func stripSupersededDeltasAndCompact(events []EventEnvelope) []EventEnvelope {
	completedSeq := make(map[string]int64)
	for _, ev := range events {
		if ev.Type == "timeline.item.completed" && ev.ItemID != "" {
			if ev.Seq > completedSeq[ev.ItemID] {
				completedSeq[ev.ItemID] = ev.Seq
			}
		}
	}
	out := make([]EventEnvelope, 0, len(events))
	for _, ev := range events {
		if ev.Type == "timeline.item.delta" && ev.ItemID != "" {
			if doneSeq, ok := completedSeq[ev.ItemID]; ok && ev.Seq < doneSeq {
				continue
			}
		}
		if ev.Type == "timeline.item.completed" && ev.Payload != nil {
			if rawItem, ok := ev.Payload["item"].(map[string]any); ok && rawItem != nil {
				compacted := CompactTimelineItem(rawItem)
				if !CanonicalJSONEquals(compacted, rawItem) {
					nextPayload := CloneMap(ev.Payload)
					nextPayload["item"] = compacted
					ev.Payload = nextPayload
				}
			}
		}
		out = append(out, ev)
	}
	return out
}

func readSessionEventsFile(dir, sessionID string) ([]EventEnvelope, error) {
	base := eventLogFileBase(sessionID)
	hot := filepath.Join(dir, base+".jsonl")
	if _, err := os.Stat(hot); err == nil {
		return readJSONLFromPath(hot, false)
	}
	cold := filepath.Join(dir, base+".jsonl.gz")
	if _, err := os.Stat(cold); err == nil {
		return readJSONLFromPath(cold, true)
	}
	return []EventEnvelope{}, nil
}

func readJSONLFromPath(path string, compressed bool) ([]EventEnvelope, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []EventEnvelope{}, nil
		}
		return nil, err
	}
	defer f.Close()

	var r io.Reader = f
	if compressed {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}

	br := bufio.NewReaderSize(r, 64*1024)
	out := []EventEnvelope{}
	needSort := false
	var lastSeq int64
	for {
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 && len(trimmed) <= maxEventLineBytes {
			var ev EventEnvelope
			if uErr := json.Unmarshal(trimmed, &ev); uErr != nil {
				// Ignore a corrupt trailing partial line left by a hard crash mid-append.
				if errors.Is(readErr, io.EOF) {
					break
				}
				return nil, uErr
			}
			if ev.Payload == nil {
				ev.Payload = map[string]any{}
			}
			norm, nErr := NormalizeEventEnvelope(ev)
			if nErr == nil {
				if norm.Seq < lastSeq {
					needSort = true
				}
				lastSeq = norm.Seq
				out = append(out, norm)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	if needSort {
		slices.SortFunc(out, func(a, b EventEnvelope) int {
			if a.Seq < b.Seq {
				return -1
			}
			if a.Seq > b.Seq {
				return 1
			}
			return 0
		})
	}
	return out, nil
}

func writeEventsJSONLFile(path string, events []EventEnvelope) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 64*1024)
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			_ = f.Close()
			return err
		}
		if _, err := bw.Write(line); err != nil {
			_ = f.Close()
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeEventsJSONLGzipFile(path string, events []EventEnvelope) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		_ = f.Close()
		return err
	}
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			_ = gz.Close()
			_ = f.Close()
			return err
		}
		if _, err := gz.Write(line); err != nil {
			_ = gz.Close()
			_ = f.Close()
			return err
		}
		if _, err := gz.Write([]byte{'\n'}); err != nil {
			_ = gz.Close()
			_ = f.Close()
			return err
		}
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func decompressGzipToFile(coldPath, hotPath string) error {
	in, err := os.Open(coldPath)
	if err != nil {
		return err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()
	tmp := hotPath + ".expand.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, gz); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, hotPath)
}

func stripEventLogSuffix(name string) (string, bool) {
	if strings.HasSuffix(name, ".jsonl") {
		return strings.TrimSuffix(name, ".jsonl"), true
	}
	if strings.HasSuffix(name, ".jsonl.gz") {
		return strings.TrimSuffix(name, ".jsonl.gz"), true
	}
	return "", false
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
	compressed := strings.HasSuffix(path, ".jsonl.gz")
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var r io.Reader = f
	if compressed {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", err
		}
		defer gz.Close()
		r = gz
	}
	needle := []byte(`"eventId":"` + targetEventID + `"`)
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, readErr := br.ReadBytes('\n')
		if bytes.Contains(line, needle) {
			var head struct {
				EventID   string `json:"eventId"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &head) == nil && head.EventID == targetEventID {
				return head.SessionID, nil
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	return "", nil
}

// Keep sql import checked only via helper parameter type.
var _ = (*sql.Tx)(nil)

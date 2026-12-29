package chatruntime

import (
	"context"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReconcileOnStartup repairs crash leftovers (.bak / .tmp), truncates corrupt or
// uncommitted ghost tails beyond SQLite's last_event_seq, and warms .idx sidecars.
func (el *EventLog) ReconcileOnStartup(ctx context.Context, sqlDB *sql.DB) error {
	if el == nil || sqlDB == nil {
		return nil
	}
	entries, err := os.ReadDir(el.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	// Step A: restore orphaned .jsonl.bak backups and sweep stale temp files.
	present := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			present[e.Name()] = struct{}{}
		}
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(el.dir, name)
		switch {
		case strings.HasSuffix(name, ".jsonl.bak"):
			hotName := strings.TrimSuffix(name, ".bak")
			if _, hasHot := present[hotName]; !hasHot {
				hotPath := filepath.Join(el.dir, hotName)
				if rErr := os.Rename(full, hotPath); rErr == nil {
					_ = syncDir(el.dir)
					el.metrics.StartupRestoredBackups.Add(1)
					present[hotName] = struct{}{}
					log.Printf("[chatruntime][eventlog] restored backup %s -> %s", name, hotName)
				}
			} else {
				_ = os.Remove(full)
			}
		case strings.HasSuffix(name, ".tmp"):
			_ = os.Remove(full)
		}
	}

	// Step B: validate every hot .jsonl prefix against SQLite last_event_seq and ensure .idx is ready.
	entries, err = os.ReadDir(el.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), eventLogExtHot) {
			continue
		}
		name := e.Name()
		hotPath := filepath.Join(el.dir, name)
		base := strings.TrimSuffix(name, eventLogExtHot)
		sessionID := base
		if strings.HasPrefix(base, "sid-") {
			if detected, dErr := peekSessionID(hotPath); dErr == nil && detected != "" {
				sessionID = detected
			}
		}
		var dbLastSeq int64
		qErr := sqlDB.QueryRowContext(ctx, `SELECT last_event_seq FROM chat_runtime_sessions WHERE session_id = ?`, sessionID).Scan(&dbLastSeq)
		if qErr == sql.ErrNoRows {
			continue
		}
		if qErr != nil {
			continue
		}
		validBytes, lastSeq, lineCount, hadCorrupt, hadGhost, scanErr := scanValidJSONLPrefix(hotPath, dbLastSeq)
		if scanErr != nil {
			log.Printf("[chatruntime][eventlog] startup scan failed for %s: %v", name, scanErr)
			continue
		}
		idxPath := filepath.Join(el.dir, base+eventIdxExt)
		if hadCorrupt || hadGhost {
			if f, oErr := os.OpenFile(hotPath, os.O_WRONLY, 0o600); oErr == nil {
				_ = f.Truncate(validBytes)
				_ = f.Sync()
				_ = f.Close()
			}
			_ = os.Remove(idxPath)
			el.metrics.StartupRepairedTails.Add(1)
			log.Printf("[chatruntime][eventlog] startup repaired tail session=%s validBytes=%d lastSeq=%d dbLastSeq=%d corrupt=%v ghost=%v lines=%d",
				sessionID, validBytes, lastSeq, dbLastSeq, hadCorrupt, hadGhost, lineCount)
		}
		if lastSeq < dbLastSeq {
			el.metrics.StartupSeqGapsDetected.Add(1)
			log.Printf("[chatruntime][eventlog] startup observed legacy seq gap session=%s jsonlLastSeq=%d dbLastSeq=%d lines=%d",
				sessionID, lastSeq, dbLastSeq, lineCount)
		}
		_, _ = loadOrRebuildIndex(hotPath, idxPath, &el.metrics)
	}
	return nil
}

type compactionCandidate struct {
	sessionID    string
	hotPath      string
	idxPath      string
	coldZstPath  string
	coldGzipPath string
	lastEventSeq int64
	isStage      bool
	hotSize      int64
	hotModTime   time.Time
}

// compactAndCompressIdle executes two-phase lock-free compaction and Zstd compression for idle hot JSONL logs.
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
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), eventLogExtHot) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		hot := filepath.Join(el.dir, entry.Name())
		sessionID := strings.TrimSuffix(entry.Name(), eventLogExtHot)
		if strings.HasPrefix(sessionID, "sid-") {
			if detected, derr := peekSessionID(hot); derr == nil && detected != "" {
				sessionID = detected
			}
		}
		el.compactOneIdleSession(ctx, db, sessionID, hot, idleAge)
	}
}

func (el *EventLog) compactOneIdleSession(ctx context.Context, db *Database, sessionID, hot string, idleAge time.Duration) {
	// Phase 1 (<1ms under db.mu): validate session idle eligibility and snapshot metadata.
	cand, ok := el.snapshotCompactionCandidate(ctx, db, sessionID, hot, idleAge)
	if !ok {
		return
	}

	// Phase 2 (ZERO locks held): read JSONL, optionally compact non-stage deltas, encode Zstd with XXH64 CRC.
	events, err := readJSONLFromPath(cand.hotPath)
	if err != nil {
		return
	}
	if !cand.isStage {
		events = stripSupersededDeltasAndCompact(events)
	}
	tmp := cand.coldZstPath + ".tmp"
	if err := writeEventsZstdFile(tmp, events); err != nil {
		_ = os.Remove(tmp)
		return
	}

	// Phase 3 (<1ms under db.mu + non-blocking cross-process write lock): revalidate and atomically swap.
	unlock, locked, lockErr := tryAcquireEventLogWriteLock(el.dir)
	if lockErr != nil || !locked {
		_ = os.Remove(tmp)
		el.metrics.CompactionsAbortedConcurrent.Add(1)
		return
	}
	defer unlock()

	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed || db.reserved || db.sqlDB == nil {
		_ = os.Remove(tmp)
		el.metrics.CompactionsAbortedConcurrent.Add(1)
		return
	}
	sess, err := scanSessionRow(querySessionByID(ctx, db.sqlDB, cand.sessionID))
	if err != nil || sess == nil ||
		(sess.State != "idle" && sess.State != "closed") ||
		sess.LastEventSeq != cand.lastEventSeq ||
		sess.UpdatedAt > db.clock()-idleAge.Milliseconds() {
		_ = os.Remove(tmp)
		el.metrics.CompactionsAbortedConcurrent.Add(1)
		return
	}
	info, err := os.Stat(cand.hotPath)
	if err != nil || info.Size() != cand.hotSize || !info.ModTime().Equal(cand.hotModTime) {
		_ = os.Remove(tmp)
		el.metrics.CompactionsAbortedConcurrent.Add(1)
		return
	}

	el.fdPool.closeSession(cand.sessionID)
	if err := os.Rename(tmp, cand.coldZstPath); err != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = syncDir(el.dir)
	_ = os.Remove(cand.hotPath)
	_ = os.Remove(cand.idxPath)
	_ = os.Remove(cand.coldGzipPath)
	el.mu.Lock()
	el.evictCacheLocked(cand.sessionID)
	el.mu.Unlock()
	el.metrics.CompactionsCompleted.Add(1)
}

func (el *EventLog) snapshotCompactionCandidate(ctx context.Context, db *Database, sessionID, hot string, idleAge time.Duration) (compactionCandidate, bool) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed || db.reserved || db.sqlDB == nil {
		return compactionCandidate{}, false
	}
	sess, err := scanSessionRow(querySessionByID(ctx, db.sqlDB, sessionID))
	if err != nil || sess == nil {
		return compactionCandidate{}, false
	}
	if (sess.State != "idle" && sess.State != "closed") || sess.UpdatedAt > db.clock()-idleAge.Milliseconds() {
		return compactionCandidate{}, false
	}
	info, err := os.Stat(hot)
	if err != nil || time.Since(info.ModTime()) < idleAge {
		return compactionCandidate{}, false
	}
	return compactionCandidate{
		sessionID:    sessionID,
		hotPath:      hot,
		idxPath:      el.idxPath(sessionID),
		coldZstPath:  el.coldZstPath(sessionID),
		coldGzipPath: el.coldGzipPath(sessionID),
		lastEventSeq: sess.LastEventSeq,
		isStage:      stageOwnedSession(sess),
		hotSize:      info.Size(),
		hotModTime:   info.ModTime(),
	}, true
}

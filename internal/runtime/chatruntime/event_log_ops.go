package chatruntime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// EventLogMetricsSnapshot captures point-in-time telemetry for EventLog durability, indexing, and compaction.
type EventLogMetricsSnapshot struct {
	Appends                      int64 `json:"appends"`
	Fsyncs                       int64 `json:"fsyncs"`
	FsyncErrors                  int64 `json:"fsyncErrors"`
	IndexHits                    int64 `json:"indexHits"`
	IndexRebuilds                int64 `json:"indexRebuilds"`
	CacheHits                    int64 `json:"cacheHits"`
	CacheMisses                  int64 `json:"cacheMisses"`
	CompactionsCompleted         int64 `json:"compactionsCompleted"`
	CompactionsAbortedConcurrent int64 `json:"compactionsAbortedConcurrent"`
	StartupRepairedTails         int64 `json:"startupRepairedTails"`
	StartupRestoredBackups       int64 `json:"startupRestoredBackups"`
	StartupSeqGapsDetected       int64 `json:"startupSeqGapsDetected"`
	TxAnomalies                  int64 `json:"txAnomalies"`
	CrossProcessLockWaits        int64 `json:"crossProcessLockWaits"`
}

type eventLogMetrics struct {
	Appends                      atomic.Int64
	Fsyncs                       atomic.Int64
	FsyncErrors                  atomic.Int64
	IndexHits                    atomic.Int64
	IndexRebuilds                atomic.Int64
	CacheHits                    atomic.Int64
	CacheMisses                  atomic.Int64
	CompactionsCompleted         atomic.Int64
	CompactionsAbortedConcurrent atomic.Int64
	StartupRepairedTails         atomic.Int64
	StartupRestoredBackups       atomic.Int64
	StartupSeqGapsDetected       atomic.Int64
	TxAnomalies                  atomic.Int64
	CrossProcessLockWaits        atomic.Int64
}

func (m *eventLogMetrics) snapshot() EventLogMetricsSnapshot {
	if m == nil {
		return EventLogMetricsSnapshot{}
	}
	return EventLogMetricsSnapshot{
		Appends:                      m.Appends.Load(),
		Fsyncs:                       m.Fsyncs.Load(),
		FsyncErrors:                  m.FsyncErrors.Load(),
		IndexHits:                    m.IndexHits.Load(),
		IndexRebuilds:                m.IndexRebuilds.Load(),
		CacheHits:                    m.CacheHits.Load(),
		CacheMisses:                  m.CacheMisses.Load(),
		CompactionsCompleted:         m.CompactionsCompleted.Load(),
		CompactionsAbortedConcurrent: m.CompactionsAbortedConcurrent.Load(),
		StartupRepairedTails:         m.StartupRepairedTails.Load(),
		StartupRestoredBackups:       m.StartupRestoredBackups.Load(),
		StartupSeqGapsDetected:       m.StartupSeqGapsDetected.Load(),
		TxAnomalies:                  m.TxAnomalies.Load(),
		CrossProcessLockWaits:        m.CrossProcessLockWaits.Load(),
	}
}

// Metrics returns an atomic snapshot of EventLog operational counters.
func (el *EventLog) Metrics() EventLogMetricsSnapshot {
	if el == nil {
		return EventLogMetricsSnapshot{}
	}
	return el.metrics.snapshot()
}

// EventSearchQuery defines a streaming search filter across hot and compressed JSONL event logs.
type EventSearchQuery struct {
	Keyword       string   `json:"keyword"`
	Types         []string `json:"types,omitempty"`
	ItemKinds     []string `json:"itemKinds,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	CaseSensitive bool     `json:"caseSensitive,omitempty"`
}

// EventSearchMatch represents a single matching event without locking SQLite.
type EventSearchMatch struct {
	SessionID string `json:"sessionId"`
	EventID   string `json:"eventId"`
	Seq       int64  `json:"seq"`
	Type      string `json:"type"`
	At        int64  `json:"at"`
	ItemID    string `json:"itemId,omitempty"`
	ItemKind  string `json:"itemKind,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
}

// ReadFromOffset performs Codex-style byte-cursor incremental reads on a hot session JSONL.
// Returns the decoded events, the next committed newline-aligned byte offset, and any I/O error.
func (el *EventLog) ReadFromOffset(sessionID string, byteOffset int64, limit int) ([]EventEnvelope, int64, error) {
	if el == nil || strings.TrimSpace(sessionID) == "" {
		return []EventEnvelope{}, byteOffset, nil
	}
	if byteOffset < 0 {
		byteOffset = 0
	}
	if limit <= 0 {
		limit = 200
	}
	hot := el.hotPath(sessionID)
	f, err := os.Open(hot)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, byteOffset, err
		}
		// Cold archive fallback: return events after byteOffset treated as 0-based count only when byteOffset==0.
		if byteOffset > 0 {
			return []EventEnvelope{}, byteOffset, nil
		}
		all, rErr := el.readSession(sessionID, false)
		if rErr != nil {
			return nil, 0, rErr
		}
		if len(all) > limit {
			all = all[:limit]
		}
		return all, int64(len(all)), nil
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, byteOffset, err
	}
	if byteOffset >= info.Size() {
		return []EventEnvelope{}, info.Size(), nil
	}
	if _, err := f.Seek(byteOffset, io.SeekStart); err != nil {
		return nil, byteOffset, err
	}
	br := bufio.NewReaderSize(f, 64*1024)
	out := make([]EventEnvelope, 0, min(limit, 64))
	nextOffset := byteOffset
	for len(out) < limit {
		line, readErr := br.ReadBytes('\n')
		if len(line) > 0 {
			if line[len(line)-1] != '\n' {
				// Partial trailing line still being flushed: stop at previous newline boundary.
				break
			}
			nextOffset += int64(len(line))
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && len(trimmed) <= maxEventLineBytes {
				if ev, dErr := decodeEventLine(trimmed); dErr == nil {
					out = append(out, ev)
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return out, nextOffset, readErr
		}
	}
	return out, nextOffset, nil
}

// SearchSessionEvents streams through a single session's JSONL / Zstd / Gzip event file
// without touching SQLite locks.
func (el *EventLog) SearchSessionEvents(ctx context.Context, sessionID string, query EventSearchQuery) ([]EventSearchMatch, error) {
	if el == nil || strings.TrimSpace(sessionID) == "" {
		return []EventSearchMatch{}, nil
	}
	path := el.existingEventFilePath(sessionID)
	if path == "" {
		return []EventSearchMatch{}, nil
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	needle := query.Keyword
	if !query.CaseSensitive {
		needle = strings.ToLower(needle)
	}

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []EventSearchMatch{}, nil
		}
		return nil, err
	}
	defer f.Close()

	r, closeCodec, err := openDecodedReader(f, detectCodecFromPath(path))
	if err != nil {
		return nil, err
	}
	defer closeCodec()

	br := bufio.NewReaderSize(r, 64*1024)
	matches := make([]EventSearchMatch, 0, min(limit, 16))
	for len(matches) < limit {
		if ctx.Err() != nil {
			return matches, ctx.Err()
		}
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 && len(trimmed) <= maxEventLineBytes {
			// Fast pre-filter before full JSON decode when keyword is provided.
			if needle != "" {
				haystack := trimmed
				if !query.CaseSensitive {
					haystack = bytes.ToLower(trimmed)
				}
				if !bytes.Contains(haystack, []byte(needle)) {
					if errors.Is(readErr, io.EOF) {
						break
					}
					continue
				}
			}
			ev, dErr := decodeEventLine(trimmed)
			if dErr == nil {
				if len(query.Types) > 0 && !slices.Contains(query.Types, ev.Type) {
					if errors.Is(readErr, io.EOF) {
						break
					}
					continue
				}
				itemKind := ""
				if item, ok := ev.Payload["item"].(map[string]any); ok && item != nil {
					itemKind = asString(item["kind"])
				}
				if len(query.ItemKinds) > 0 && !slices.Contains(query.ItemKinds, itemKind) {
					if errors.Is(readErr, io.EOF) {
						break
					}
					continue
				}
				matches = append(matches, EventSearchMatch{
					SessionID: ev.SessionID,
					EventID:   ev.EventID,
					Seq:       ev.Seq,
					Type:      ev.Type,
					At:        ev.At,
					ItemID:    ev.ItemID,
					ItemKind:  itemKind,
					Snippet:   buildEventSnippet(trimmed, needle, query.CaseSensitive),
				})
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return matches, readErr
		}
	}
	return matches, nil
}

// SearchSessions searches across multiple sessions sequentially with a shared match cap.
func (el *EventLog) SearchSessions(ctx context.Context, sessionIDs []string, query EventSearchQuery) ([]EventSearchMatch, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	out := make([]EventSearchMatch, 0, min(limit, 32))
	for _, sid := range sessionIDs {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		rem := limit - len(out)
		if rem <= 0 {
			break
		}
		q := query
		q.Limit = rem
		m, err := el.SearchSessionEvents(ctx, sid, q)
		if err != nil {
			return out, err
		}
		out = append(out, m...)
	}
	return out, nil
}

// ForkSessionLog copies events with seq <= throughSeq from srcSessionID into dstSessionID's hot JSONL
// (preserving seq order, rebasing sessionId, building .idx atomically, and fsyncing).
func (el *EventLog) ForkSessionLog(srcSessionID, dstSessionID string, throughSeq int64) (int, error) {
	if el == nil || strings.TrimSpace(srcSessionID) == "" || strings.TrimSpace(dstSessionID) == "" {
		return 0, nil
	}
	srcEvents, err := el.readSession(srcSessionID, false)
	if err != nil {
		return 0, err
	}
	unlock, err := acquireEventLogWriteLock(el.dir, sqliteBusyTimeoutMS*time.Millisecond, &el.metrics)
	if err != nil {
		return 0, err
	}
	defer unlock()

	forked := make([]EventEnvelope, 0, len(srcEvents))
	for _, ev := range srcEvents {
		if throughSeq > 0 && ev.Seq > throughSeq {
			break
		}
		cp := ev
		cp.SessionID = dstSessionID
		forked = append(forked, cp)
	}
	dstHot := el.hotPath(dstSessionID)
	dstIdx := el.idxPath(dstSessionID)
	tmp := dstHot + ".tmp"
	_, entries, err := writeEventsJSONLFile(tmp, forked)
	if err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	el.fdPool.closeSession(dstSessionID)
	if err := os.Rename(tmp, dstHot); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	_ = syncDir(el.dir)
	_ = writeIndexFile(dstIdx, entries)
	el.mu.Lock()
	el.putCacheLocked(dstSessionID, forked)
	el.mu.Unlock()
	return len(forked), nil
}

func buildEventSnippet(raw []byte, needle string, caseSensitive bool) string {
	const maxLen = 160
	if len(raw) == 0 {
		return ""
	}
	s := string(raw)
	if needle == "" {
		if len(s) > maxLen {
			return s[:maxLen]
		}
		return s
	}
	searchIn := s
	if !caseSensitive {
		searchIn = strings.ToLower(s)
	}
	idx := strings.Index(searchIn, needle)
	if idx < 0 {
		if len(s) > maxLen {
			return s[:maxLen]
		}
		return s
	}
	start := idx - 40
	if start < 0 {
		start = 0
	}
	end := start + maxLen
	if end > len(s) {
		end = len(s)
	}
	return s[start:end]
}


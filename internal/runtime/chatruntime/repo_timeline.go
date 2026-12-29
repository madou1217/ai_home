package chatruntime

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
)

// ReadTimelinePage 保留事件仓库的单页上限。Store 的条目分页另有 200 条上限。
func (r *EventRepository) ReadTimelinePage(ctx context.Context, sessionID, before string, limit int) ([]EventEnvelope, bool, error) {
	if limit <= 0 {
		limit = InitialTimelineItemLimit
	}
	var events []EventEnvelope
	var more bool
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		var err error
		events, more, err = readTimelinePageFromLog(r.db.eventLog, sessionID, before, min(limit, 100), rawTimeline)
		return err
	})
	return events, more, err
}

func readTimelinePageFromLog(el *EventLog, sessionID, before string, limit int, mode timelineReadMode) ([]EventEnvelope, bool, error) {
	events := []EventEnvelope{}
	more, err := scanTimelinePagesFromLog(el, sessionID, before, limit, 1, mode, func(page []EventEnvelope) bool {
		events = page
		return false
	})
	return events, more, err
}

type timelineReadMode uint8

const (
	rawTimeline timelineReadMode = iota
	chatProjection
)

func projectionMode(session *Session) timelineReadMode {
	// Only Go Chat writes deltas keyed by the same ID as the full item.
	// Native imports, stage receipts and raw event readers need full history.
	if IsChatSession(session) && session.RuntimeBinding["version"] == "go-chat-v2" && !stageOwnedSession(session) {
		return chatProjection
	}
	return rawTimeline
}

type timelineKey struct {
	id       string
	firstSeq int64
}

func scanTimelinePagesFromLog(el *EventLog, sessionID, before string, size, pages int, mode timelineReadMode, next func([]EventEnvelope) bool) (bool, error) {
	if cached, ok := el.cachedEvents(sessionID); ok {
		return scanTimelinePagesFromSlice(cached, before, size, pages, mode, next)
	}
	if hot, entries, ok := el.hotIndexIfAvailable(sessionID); ok {
		return indexedTimelineScan(hot, entries, before, size, pages, mode, next)
	}
	all, err := el.readSession(sessionID, false)
	if err != nil {
		return false, err
	}
	return scanTimelinePagesFromSlice(all, before, size, pages, mode, next)
}

func scanTimelinePagesFromSlice(all []EventEnvelope, before string, size, pages int, mode timelineReadMode, next func([]EventEnvelope) bool) (bool, error) {
	keys, err := timelineKeysFromEvents(all, strings.TrimSpace(before), size*pages+1)
	if err != nil {
		return false, err
	}
	for len(keys) > 0 && pages > 0 {
		n := min(size, len(keys))
		events := timelineEventsFromSlice(all, keys[:n], mode)
		keys = keys[n:]
		if !next(events) {
			break
		}
		pages--
	}
	return len(keys) > 0, nil
}

func timelineKeysFromEvents(all []EventEnvelope, before string, limit int) ([]timelineKey, error) {
	firstSeqByItem := make(map[string]int64)
	for _, ev := range all {
		id := strings.TrimSpace(ev.ItemID)
		if id == "" || !strings.HasPrefix(ev.Type, "timeline.item.") {
			continue
		}
		if prev, exists := firstSeqByItem[id]; !exists || ev.Seq < prev {
			firstSeqByItem[id] = ev.Seq
		}
	}
	hasBefore := false
	var beforeSeq int64
	if before != "" {
		seq, ok := firstSeqByItem[before]
		if !ok {
			return nil, NewError("chat_timeline_cursor_not_found", http.StatusBadRequest, nil)
		}
		hasBefore = true
		beforeSeq = seq
	}
	keys := make([]timelineKey, 0, len(firstSeqByItem))
	for id, firstSeq := range firstSeqByItem {
		if hasBefore && firstSeq >= beforeSeq {
			continue
		}
		keys = append(keys, timelineKey{id: id, firstSeq: firstSeq})
	}
	slices.SortFunc(keys, func(a, b timelineKey) int {
		if c := cmp.Compare(b.firstSeq, a.firstSeq); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	if len(keys) > limit {
		keys = keys[:limit]
	}
	return keys, nil
}

func timelineEventsFromSlice(all []EventEnvelope, keys []timelineKey, mode timelineReadMode) []EventEnvelope {
	selected := make(map[string]struct{}, len(keys))
	minSeq := keys[len(keys)-1].firstSeq
	for _, k := range keys {
		selected[k.id] = struct{}{}
	}
	lastFull := map[string]int64{}
	if mode == chatProjection {
		for _, ev := range all {
			if ev.Seq < minSeq {
				continue
			}
			if _, ok := selected[ev.ItemID]; !ok {
				continue
			}
			switch ev.Type {
			case "timeline.item.started", "timeline.item.updated", "timeline.item.completed":
				if ev.Seq > lastFull[ev.ItemID] {
					lastFull[ev.ItemID] = ev.Seq
				}
			}
		}
	}
	events := make([]EventEnvelope, 0)
	for _, ev := range all {
		if ev.Seq < minSeq || !strings.HasPrefix(ev.Type, "timeline.item.") {
			continue
		}
		if _, ok := selected[ev.ItemID]; !ok {
			continue
		}
		if mode == chatProjection && ev.Type == "timeline.item.delta" && ev.Seq <= lastFull[ev.ItemID] {
			continue
		}
		events = append(events, ev)
	}
	slices.SortFunc(events, func(a, b EventEnvelope) int { return cmp.Compare(a.Seq, b.Seq) })
	return events
}

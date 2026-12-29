package chatruntime

import (
	"context"
	"database/sql"
)

// Read the session, its cursor and the rows it describes from the same
// SQLite snapshot. Never mix a newer event or retry with an older throughSeq.
func (s *Store) readSessionView(ctx context.Context, sessionID string, read func(*sql.Tx, *Session) error) error {
	return s.db.withReadTx(ctx, func(tx *sql.Tx) error {
		session, err := s.Sessions.requireTx(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		return read(tx, session)
	})
}

// ReadTimeline 分页查询指定会话的时间线条目。
func (s *Store) ReadTimeline(ctx context.Context, sessionID, before string, limit int) (*TimelinePage, error) {
	if limit <= 0 {
		limit = InitialTimelineItemLimit
	} else if limit > 200 {
		limit = 200
	}
	var session *Session
	var events []EventEnvelope
	var hasMore bool
	err := s.readSessionView(ctx, sessionID, func(tx *sql.Tx, current *Session) error {
		session = current
		var err error
		events, hasMore, err = readTimelinePageFromLog(s.db.eventLog, session.SessionID, before, limit, projectionMode(session))
		return err
	})
	if err != nil {
		return nil, err
	}
	items := projectSessionTimeline(session, events)
	var nextBefore *string
	if hasMore && len(items) > 0 {
		id := items[0].ID
		nextBefore = &id
	}
	return &TimelinePage{
		SessionID:  session.SessionID,
		Items:      items,
		HasMore:    hasMore,
		NextBefore: nextBefore,
		ThroughSeq: session.LastEventSeq,
	}, nil
}

// ReadInitialTimeline 按整页向前补够最低对话消息数，保留最后一页的全部条目和游标。
func (s *Store) ReadInitialTimeline(ctx context.Context, sessionID string) ([]TimelineItem, bool, error) {
	var items []TimelineItem
	var more bool
	err := s.readSessionView(ctx, sessionID, func(tx *sql.Tx, session *Session) error {
		var err error
		items, more, err = readInitialTimelineFromLog(s.db.eventLog, session)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return items, more, nil
}

func readInitialTimelineFromLog(el *EventLog, session *Session) ([]TimelineItem, bool, error) {
	const pages = (InitialTimelineItemCeiling + InitialTimelineItemLimit - 1) / InitialTimelineItemLimit
	timeline := []TimelineItem{}
	messages := 0
	hasMore, err := scanTimelinePagesFromLog(el, session.SessionID, "", InitialTimelineItemLimit, pages, projectionMode(session), func(events []EventEnvelope) bool {
		// All items include late updates, even those after the page cursor.
		items := projectSessionTimeline(session, events)
		for _, item := range items {
			if item.Kind == "message" {
				messages++
			}
		}
		timeline = append(items, timeline...)
		return len(items) > 0 && messages < InitialTimelineMinMessages && len(timeline) < InitialTimelineItemCeiling
	})
	if err != nil {
		return nil, false, err
	}
	return timeline, hasMore, nil
}

// GetSnapshot 读取会话的权威完整快照（状态、队列、活跃交互、首屏时间线及最近失败轮次）。
func (s *Store) GetSnapshot(ctx context.Context, sessionID string) (*Snapshot, error) {
	var snap *Snapshot
	err := s.readSessionView(ctx, sessionID, func(tx *sql.Tx, session *Session) error {
		var err error
		snap, err = s.snapshotTx(ctx, tx, session)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func (s *Store) snapshotTx(ctx context.Context, tx *sql.Tx, session *Session) (*Snapshot, error) {
	sessionID := session.SessionID
	timeline, hasMore, err := readInitialTimelineFromLog(s.db.eventLog, session)
	if err != nil {
		return nil, err
	}
	queue, err := listQueueTx(ctx, tx, sessionID, true)
	if err != nil {
		return nil, err
	}
	interactions, err := listActiveInteractions(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	lookup, err := s.FailedTurns.readWithQuerier(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	var nextBefore *string
	if hasMore && len(timeline) > 0 {
		id := timeline[0].ID
		nextBefore = &id
	}
	snap := &Snapshot{
		SessionID:          sessionID,
		State:              session.State,
		ThroughSeq:         session.LastEventSeq,
		ActiveTurn:         CloneActiveTurn(session.ActiveTurn),
		Policy:             CloneMap(session.Policy),
		Queue:              queue,
		Interactions:       interactions,
		Timeline:           timeline,
		TimelineHasMore:    hasMore,
		TimelineNextBefore: nextBefore,
	}
	if lookup != nil {
		snap.FailedTurn = lookup.Failure
	}
	if len(session.RuntimeBinding) > 0 {
		snap.RuntimeBinding = CloneMap(session.RuntimeBinding)
	}
	if len(session.CapabilitySnapshot) > 0 {
		snap.CapabilitySnapshot = CloneMap(session.CapabilitySnapshot)
	}
	return normalizeSnapshot(snap), nil
}

func normalizeSnapshot(snap *Snapshot) *Snapshot {
	if snap.Queue == nil {
		snap.Queue = []QueueEntry{}
	}
	if snap.Interactions == nil {
		snap.Interactions = []Interaction{}
	}
	if snap.Timeline == nil {
		snap.Timeline = []TimelineItem{}
	}
	if snap.Policy == nil {
		snap.Policy = map[string]any{}
	}
	if _, err := ValidateSessionState(snap.State); err != nil {
		snap.State = "idle"
	}
	return snap
}

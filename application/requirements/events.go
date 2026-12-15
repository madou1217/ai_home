package requirements

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrEventQuery       = errors.New("requirements_events_query_invalid")
	ErrEventCursorStale = errors.New("requirements_events_cursor_stale")
)

// EventQuery addresses one immutable ordering and one explicitly scoped view.
// After is consumed oldest-first so a burst larger than a page cannot be lost.
type EventQuery struct {
	Limit  int
	View   string
	Scope  string
	Stage  string
	RunID  string
	Before string
	After  string
}

func (q EventQuery) Normalized() (EventQuery, error) {
	q.View, q.Scope, q.Stage = strings.TrimSpace(q.View), strings.TrimSpace(q.Scope), strings.TrimSpace(q.Stage)
	q.RunID = strings.TrimSpace(q.RunID)
	if q.Limit == 0 {
		q.Limit = 100
	}
	if q.View == "" {
		q.View = "activity"
	}
	if q.Scope == "" {
		q.Scope = "all"
	}
	if q.Stage == "" {
		q.Stage = "all"
	}
	if q.Limit < 1 || q.Limit > 500 || len(q.RunID) > 256 || len(q.Before) > 1024 || len(q.After) > 1024 || q.Before != "" && q.After != "" {
		return q, fmt.Errorf("%w: limit 必须为 1–500，before 与 after 互斥", ErrEventQuery)
	}
	if q.View != "activity" && q.View != "raw" || q.Scope != "all" && q.Scope != "steps" && q.Scope != "decisions" || q.Stage != "all" && q.Stage != "plan" && q.Stage != "do" && q.Stage != "review" {
		return q, fmt.Errorf("%w: 未知的时间线视图或筛选", ErrEventQuery)
	}
	return q, nil
}

// TimelineEvent adds a durable insertion sequence without changing legacy Event
// writers. Stage is read from this event's persisted run, never the active run.
type TimelineEvent struct {
	Event
	Sequence int64  `json:"sequence"`
	Stage    string `json:"stage,omitempty"`
}

type EventPageInfo struct {
	Direction    string `json:"direction"`
	Order        string `json:"order"`
	View         string `json:"view"`
	Scope        string `json:"scope"`
	Stage        string `json:"stage"`
	RunID        string `json:"runId,omitempty"`
	Limit        int    `json:"limit"`
	HasMore      bool   `json:"hasMore"`
	NextCursor   string `json:"nextCursor,omitempty"`
	BeforeCursor string `json:"beforeCursor,omitempty"`
	// Head and after pages carry a consumed watermark, including filtered rows.
	// Older-history pages omit it and cannot reset the live refresh position.
	AfterCursor string `json:"afterCursor,omitempty"`
}

type EventPage struct {
	Events []TimelineEvent `json:"events"`
	Page   EventPageInfo   `json:"page"`
}

type eventPageStore interface {
	ListEventPage(context.Context, string, EventQuery) (EventPage, error)
}

func (service *Service) EventsPage(ctx context.Context, id string, query EventQuery) (EventPage, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return EventPage{}, fmt.Errorf("%w: 缺少需求 ID", ErrEventQuery)
	}
	query, err := query.Normalized()
	if err != nil {
		return EventPage{}, err
	}
	store, ok := service.store.(eventPageStore)
	if !ok {
		return EventPage{}, ErrUnavailable
	}
	page, err := store.ListEventPage(ctx, id, query)
	for i := range page.Events {
		page.Events[i].displayFailure()
	}
	return page, err
}

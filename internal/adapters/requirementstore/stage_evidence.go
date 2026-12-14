package requirementstore

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/application/requirements"
)

// ListStageEvidence reads only the worker receipts and their lifetime fences
// in one SQLite snapshot. Poll events must neither hide nor evict a contributor.
func (store *Store) ListStageEvidence(ctx context.Context, id string, firstRevision int) ([]requirements.TimelineEvent, error) {
	const limit = 10000
	rows, err := store.db.QueryContext(ctx, `SELECT o.sequence, e.kind, e.message, e.at_ms, e.metadata_json
        FROM requirement_event_order o JOIN requirement_events e ON e.id = o.event_id
        WHERE o.requirement_id = ? AND e.requirement_id = ? AND e.kind IN
        ('turn.started','step.completed','step.progress','stage.replan','stage.completed','stage.paused',
         'stage.failed','stage.blocked','stage.cancelled','stage.outcome_unknown','loop.continue','loop.waiting')
        AND json_extract(e.metadata_json,'$.revision') >= ?
        AND (e.kind <> 'step.progress' OR json_extract(e.metadata_json,'$.stepStatus') = 'done')
        ORDER BY o.sequence LIMIT ?`, id, id, firstRevision, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []requirements.TimelineEvent
	for rows.Next() {
		if len(events) == limit {
			return nil, fmt.Errorf("%w: 阶段证据过多，未截断验收", requirements.ErrConflict)
		}
		var metadata string
		e := requirements.TimelineEvent{Event: requirements.Event{StepIndex: -1}}
		if err := rows.Scan(&e.Sequence, &e.Kind, &e.Message, &e.At, &metadata); err != nil {
			return nil, err
		}
		if err := decodeEventMetadata(metadata, &e.Event); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

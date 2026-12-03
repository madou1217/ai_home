package requirementstore

import "context"

// HasRequirementEvent looks up an exact durable receipt by its primary key.
func (store *Store) HasRequirementEvent(ctx context.Context, requirementID, eventID, kind string) (bool, error) {
	var found bool
	err := store.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM requirement_events WHERE id=? AND requirement_id=? AND kind=?)",
		eventID, requirementID, kind).Scan(&found)
	return found, err
}

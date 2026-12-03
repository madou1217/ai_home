package requirementstore

import "context"

// The explicit INTEGER PRIMARY KEY survives VACUUM. Existing event bodies,
// timestamps and metadata are untouched. Rowid is used only to assign the initial
// ordering while BEGIN IMMEDIATE excludes concurrent inserts.
const eventOrderSchema = `
CREATE TABLE IF NOT EXISTS requirement_event_order (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id TEXT NOT NULL UNIQUE REFERENCES requirement_events(id) ON DELETE CASCADE,
    requirement_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS requirement_event_order_requirement
    ON requirement_event_order(requirement_id, sequence);
CREATE INDEX IF NOT EXISTS requirement_events_poll_identity
    ON requirement_events(requirement_id, kind, message)
    WHERE kind IN ('stage.running', 'stage.observed');
INSERT INTO requirement_event_order(event_id, requirement_id)
    SELECT e.id, e.requirement_id FROM requirement_events e
    LEFT JOIN requirement_event_order o ON o.event_id = e.id
    WHERE o.event_id IS NULL ORDER BY e.rowid;
CREATE TRIGGER IF NOT EXISTS requirement_event_order_insert
AFTER INSERT ON requirement_events
BEGIN
    INSERT INTO requirement_event_order(event_id, requirement_id)
    VALUES (NEW.id, NEW.requirement_id);
END;
`

func (store *Store) migrateEventOrder(ctx context.Context) error {
	connection, err := store.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	if _, err = connection.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer connection.ExecContext(context.Background(), "ROLLBACK")
	if _, err = connection.ExecContext(ctx, eventOrderSchema); err != nil {
		return err
	}
	_, err = connection.ExecContext(ctx, "COMMIT")
	return err
}

package requirementstore

import (
	"context"
	"database/sql"

	"github.com/madou1217/ai_home/application/requirements"
)

type snapshotReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// ReadSchedulerSnapshot releases the reader before the service projects accounts,
// consults workspaces or waits on the scheduler. Never return a partial snapshot.
func (store *Store) ReadSchedulerSnapshot(ctx context.Context) (requirements.Snapshot, error) {
	var empty requirements.Snapshot
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	settings, err := getSchedulerSettings(ctx, tx)
	if err != nil {
		return empty, err
	}
	items, err := listRequirements(ctx, tx)
	if err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, err
	}
	return requirements.Snapshot{Requirements: items, Settings: settings}, nil
}

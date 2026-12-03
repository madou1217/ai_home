package requirementstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
)

// statementExecutor is shared by the normal write paths and transactional writes.
type statementExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// SaveRequirementWithEvent atomically persists a workflow transition and its
// timeline evidence. A failed event insert must never leave the new state saved.
func (store *Store) SaveRequirementWithEvent(ctx context.Context, requirement requirements.Requirement, event requirements.Event) error {
	if strings.TrimSpace(requirement.ID) == "" || event.RequirementID != requirement.ID {
		return errors.New("requirement_event_requirement_mismatch")
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if err := saveRequirement(ctx, transaction, requirement); err != nil {
		return err
	}
	if err := appendEvent(ctx, transaction, event); err != nil {
		return err
	}
	return transaction.Commit()
}

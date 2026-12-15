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
	return store.SaveRequirementWithEvents(ctx, requirement, []requirements.Event{event})
}

// SaveRequirementWithEvents commits the complete step projection, read cursor and
// all corresponding timeline entries. A retry sees either the previous page or
// the complete new page, never a partly advanced plan.
func (store *Store) SaveRequirementWithEvents(ctx context.Context, requirement requirements.Requirement, events []requirements.Event) error {
	return store.saveWithEvents(ctx, requirement, events, nil)
}

// SaveRequirementEdit uses the same transaction as stage writes but requires an existing version.
func (store *Store) SaveRequirementEdit(ctx context.Context, requirement requirements.Requirement, expectedUpdatedAt int64, event requirements.Event, additional ...requirements.Event) error {
	if expectedUpdatedAt <= 0 || requirement.UpdatedAt <= expectedUpdatedAt {
		return requirements.ErrEditConflict
	}
	return store.saveWithEvents(ctx, requirement, append([]requirements.Event{event}, additional...), &expectedUpdatedAt)
}

func (store *Store) saveWithEvents(ctx context.Context, requirement requirements.Requirement, events []requirements.Event, expected *int64) error {
	if strings.TrimSpace(requirement.ID) == "" {
		return errors.New("missing_requirement_id")
	}
	for _, event := range events {
		if event.RequirementID != requirement.ID {
			return errors.New("requirement_event_requirement_mismatch")
		}
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if err := saveRequirement(ctx, transaction, requirement, expected); err != nil {
		return err
	}
	for _, event := range events {
		if err := appendEvent(ctx, transaction, event); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

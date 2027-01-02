package requirementstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
)

// requirementWorkflow keeps execution context and revision history together.
// The step index is deliberately not omitted: zero is the first step; -1 means
// no step has been reported, including records created before this schema.
type requirementWorkflow struct {
	Workflow            *requirements.WorkflowConfig    `json:"workflow,omitempty"`
	ActiveStageRunID    string                          `json:"activeStageRunId,omitempty"`
	StageRuns           []requirements.StageRun         `json:"stageRuns,omitempty"`
	CurrentStepIndex    int                             `json:"currentStepIndex"`
	CurrentAction       string                          `json:"currentAction,omitempty"`
	NextAction          string                          `json:"nextAction,omitempty"`
	ExecutionRevision   int                             `json:"executionRevision,omitempty"`
	Interventions       []requirements.Intervention     `json:"interventions,omitempty"`
	DependsOn           []string                        `json:"dependsOn,omitempty"`
	AssignedServiceTier string                          `json:"assignedServiceTier,omitempty"`
	ReviewSummary       string                          `json:"reviewSummary,omitempty"`
	ReviewedAt          int64                           `json:"reviewedAt,omitempty"`
	ReviewedRevision    int                             `json:"reviewedRevision,omitempty"`
	ReviewedCommitSHA   string                          `json:"reviewedCommitSha,omitempty"`
	ReviewedCommitMode  string                          `json:"reviewedCommitMode,omitempty"`
	ReviewSnapshot      *requirements.ReviewSnapshot    `json:"reviewSnapshot,omitempty"`
	Publication         *requirements.SourcePublication `json:"publication,omitempty"`

	RequirePublishedDeps bool   `json:"requirePublishedDependencies,omitempty"`
	PendingSourceLoop    string `json:"pendingSourceLoop,omitempty"`
}

func encodeRequirementWorkflow(requirement requirements.Requirement) ([]byte, error) {
	return json.Marshal(requirementWorkflow{
		Workflow: requirement.Workflow, ActiveStageRunID: requirement.ActiveStageRunID, StageRuns: requirement.StageRuns,
		CurrentStepIndex:    requirement.CurrentStepIndex,
		CurrentAction:       requirement.CurrentAction,
		NextAction:          requirement.NextAction,
		ExecutionRevision:   requirement.ExecutionRevision,
		Interventions:       requirement.Interventions,
		DependsOn:           requirement.DependsOn,
		AssignedServiceTier: requirement.AssignedServiceTier,
		ReviewSummary:       requirement.ReviewSummary,
		ReviewedAt:          requirement.ReviewedAt,
		ReviewedRevision:    requirement.ReviewedRevision,
		ReviewedCommitSHA:   requirement.ReviewedCommitSHA,
		ReviewedCommitMode:  requirement.ReviewedCommitMode,
		ReviewSnapshot:      requirement.ReviewSnapshot,
		Publication:         requirement.Publication,

		RequirePublishedDeps: requirement.RequirePublishedDeps,
		PendingSourceLoop:    requirement.PendingSourceLoop,
	})
}

func decodeRequirementWorkflow(raw string, requirement *requirements.Requirement) error {
	workflow := requirementWorkflow{CurrentStepIndex: -1}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &workflow); err != nil {
			return fmt.Errorf("decode requirement %q workflow: %w", requirement.ID, err)
		}
	}
	requirement.Workflow, requirement.ActiveStageRunID, requirement.StageRuns = workflow.Workflow, workflow.ActiveStageRunID, workflow.StageRuns
	for _, r := range workflow.StageRuns {
		if r.ID == workflow.ActiveStageRunID && r.Revision == workflow.ExecutionRevision {
			requirement.ActiveStage, requirement.ActiveStageStatus = r.Stage, r.Status
			break
		}
	}
	requirement.CurrentStepIndex = workflow.CurrentStepIndex
	requirement.CurrentAction = workflow.CurrentAction
	requirement.NextAction = workflow.NextAction
	requirement.ExecutionRevision = workflow.ExecutionRevision
	requirement.Interventions = workflow.Interventions
	requirement.DependsOn = workflow.DependsOn
	requirement.RequirePublishedDeps = workflow.RequirePublishedDeps
	requirement.PendingSourceLoop = workflow.PendingSourceLoop
	requirement.AssignedServiceTier = workflow.AssignedServiceTier
	requirement.ReviewSummary = workflow.ReviewSummary
	requirement.ReviewedAt = workflow.ReviewedAt
	requirement.ReviewedRevision = workflow.ReviewedRevision
	requirement.ReviewedCommitSHA = workflow.ReviewedCommitSHA
	requirement.ReviewedCommitMode = workflow.ReviewedCommitMode
	requirement.ReviewSnapshot = workflow.ReviewSnapshot
	requirement.Publication = workflow.Publication
	return nil
}

type eventMetadata struct {
	StageRunID  string `json:"stageRunId,omitempty"`
	TurnID      string `json:"turnId,omitempty"`
	StepIndex   int    `json:"stepIndex"`
	StepStatus  string `json:"stepStatus,omitempty"`
	Progress    int    `json:"progress,omitempty"`
	Revision    int    `json:"revision,omitempty"`
	Actor       string `json:"actor,omitempty"`
	ActorSource string `json:"actorSource,omitempty"`
	ReviewRunID string `json:"reviewRunId,omitempty"`
}

func encodeEventMetadata(event requirements.Event) ([]byte, error) {
	return json.Marshal(eventMetadata{
		StageRunID: event.StageRunID, TurnID: event.TurnID,
		StepIndex: event.StepIndex, StepStatus: event.StepStatus,
		Progress: event.Progress, Revision: event.Revision, Actor: event.Actor,
		ActorSource: event.ActorSource, ReviewRunID: event.ReviewRunID,
	})
}

func decodeEventMetadata(raw string, event *requirements.Event) error {
	metadata := eventMetadata{StepIndex: -1}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
			return fmt.Errorf("decode requirement event %q metadata: %w", event.ID, err)
		}
	}
	event.StageRunID, event.TurnID = metadata.StageRunID, metadata.TurnID
	event.StepIndex = metadata.StepIndex
	event.StepStatus = metadata.StepStatus
	event.Progress = metadata.Progress
	event.Revision = metadata.Revision
	event.Actor = metadata.Actor
	event.ActorSource = metadata.ActorSource
	event.ReviewRunID = metadata.ReviewRunID
	return nil
}

// migrateWorkflowSchema adds the two payload columns without rewriting old
// requirements or inventing execution evidence. BEGIN IMMEDIATE serializes
// startup migrations when multiple server processes share the database.
func (store *Store) migrateWorkflowSchema(ctx context.Context) error {
	connection, err := store.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	if _, err := connection.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer connection.ExecContext(context.Background(), "ROLLBACK")

	for _, migration := range []struct {
		table  string
		column string
	}{
		{table: "requirements", column: "workflow_json"},
		{table: "requirement_events", column: "metadata_json"},
	} {
		rows, err := connection.QueryContext(ctx, "PRAGMA table_info("+migration.table+")")
		if err != nil {
			return err
		}
		exists := false
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				_ = rows.Close()
				return err
			}
			exists = exists || name == migration.column
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := connection.ExecContext(ctx, "ALTER TABLE "+migration.table+" ADD COLUMN "+migration.column+" TEXT NOT NULL DEFAULT '{}'"); err != nil {
			return err
		}
	}
	_, err = connection.ExecContext(ctx, "COMMIT")
	return err
}

package requirements

import (
	"context"
	"fmt"
	"strings"
)

// ProgressSummaryLimit bounds activity previews, not the evidence passed to Review.
const ProgressSummaryLimit = 360

// ApplyProgress accepts actual runtime events, fencing paused work and stale turns.
// A model's finishing turn does not by itself prove that a requirement is complete.
func (service *Service) ApplyProgress(ctx context.Context, requirementID string, update ProgressUpdate) {
	_ = service.applyProgressUpdate(ctx, requirementID, update)
}
func (service *Service) applyProgressUpdate(ctx context.Context, requirementID string, update ProgressUpdate) error {
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	item, err := service.store.GetRequirement(ctx, requirementID)
	if err != nil {
		return err
	}
	if !item.IsActive() || item.Status == StatusPaused {
		return nil
	}
	if item.Workflow != nil {
		return nil
	}
	event := service.projectProgress(&item, update)
	if event == nil {
		return nil
	}
	if err := service.store.SaveRequirementWithEvent(ctx, item, *event); err != nil {
		return err
	}
	service.Notify()
	return nil
}

// A resume keeps the session and revision, not the owner of an unfinished
// report. Only a bound worker update can replace it. Tool activity, untouched
// steps and completed contributions retain their existing evidence.
func (step *Step) beginStageReport(runID string) {
	if step.Status == "done" || step.ReportStageRunID == runID {
		return
	}
	step.ReportStageRunID = runID
	step.StartedAt = 0
	step.OutputSummary = ""
	step.BlockedReason = ""
}

// projectProgress produces an event without performing I/O. Stage replay uses the
// same semantics as legacy execution and commits a whole canonical page atomically.
func (service *Service) projectProgress(item *Requirement, update ProgressUpdate) *Event {
	// Loop completion is settled atomically with a receipt bound to its turn and revision.
	if item.Mode == ModeLoop && update.Status == StatusCompleted {
		return nil
	}
	if update.SessionID != "" && item.SessionID != "" && update.SessionID != item.SessionID {
		return nil
	}
	if update.TurnID != "" && item.TurnID != "" && update.TurnID != item.TurnID && update.Kind != "turn.started" {
		return nil
	}
	delivered := 0
	if update.Kind == "turn.started" {
		for index := range item.Interventions {
			entry := &item.Interventions[index]
			if entry.Status == "pending" && entry.appliesToRevision(item.ExecutionRevision) {
				entry.Status = "applied"
				entry.AppliedAt = service.Now()
				delivered++
			}
		}
	}
	beforeNote, beforeAction, beforeStatus, beforeProgress := item.ProgressNote, item.CurrentAction, item.Status, item.Progress
	if item.SessionID == "" && update.SessionID != "" {
		item.SessionID = update.SessionID
	}
	if update.TurnID != "" {
		item.TurnID = update.TurnID
	}
	if update.Kind == "turn.started" && item.StartedAt == 0 {
		item.StartedAt = service.Now()
	}
	if update.Note != "" {
		item.ProgressNote = strings.TrimSpace(update.Note)
	}
	if update.CurrentAction != "" {
		item.CurrentAction = strings.TrimSpace(update.CurrentAction)
	}
	if update.NextAction != "" {
		item.NextAction = strings.TrimSpace(update.NextAction)
	}
	if update.LastError != "" {
		item.LastError = update.LastError
	}
	eventKind := strings.TrimSpace(update.Kind)
	if eventKind == "" {
		eventKind = "progress"
	}
	eventStep := item.CurrentStepIndex
	stepChanged := false
	if update.StepIndex >= 0 && update.StepIndex < len(item.Steps) && update.StepStatus != "" {
		step := &item.Steps[update.StepIndex]
		previous := step.Status
		switch update.StepStatus {
		case "pending", "running", "done", "blocked":
			// A corrected revision is reset explicitly; late/duplicate worker messages
			// cannot silently regress a completed step within the same revision.
			if previous != "done" || update.StepStatus == "done" {
				if item.Workflow != nil && update.StageRunID != "" && update.Actor == "worker" {
					step.beginStageReport(update.StageRunID)
				}
				step.Status = update.StepStatus
				item.CurrentStepIndex, eventStep = update.StepIndex, update.StepIndex
				if step.StartedAt == 0 && (step.Status == "running" || step.Status == "done") {
					step.StartedAt = service.Now()
				}
				if step.Status == "done" && step.CompletedAt == 0 {
					step.CompletedAt = service.Now()
					step.ReportStageRunID = ""
				}
				if update.InputSummary != "" {
					step.InputSummary = update.InputSummary
					stepChanged = true
				}
				if update.OutputSummary != "" {
					step.OutputSummary = update.OutputSummary
					stepChanged = true
				}
				if update.BlockedReason != "" {
					step.BlockedReason = update.BlockedReason
					stepChanged = true
				}
				if step.Status != "blocked" {
					step.BlockedReason = ""
				}
				if update.CurrentAction == "" && (item.CurrentAction == "" || previous != step.Status) {
					item.CurrentAction = step.Text
				}
				if previous != step.Status {
					stepChanged = true
					switch step.Status {
					case "running":
						eventKind = "step.started"
					case "done":
						eventKind = "step.completed"
					case "blocked":
						eventKind = "step.blocked"
					default:
						eventKind = "step.updated"
					}
				} else if update.Kind == "" {
					eventKind = "step.progress"
				}
				if update.NextAction == "" && (item.NextAction == "" || (previous != step.Status && step.Status == "done")) {
					item.NextAction = ""
					for index := update.StepIndex + 1; index < len(item.Steps); index++ {
						if item.Steps[index].Status != "done" {
							item.NextAction = item.Steps[index].Text
							break
						}
					}
				}
			}
		}
	}
	item.Progress = executionProgress(item.Steps)
	if update.Status != "" {
		status, statusErr := NormalizeStatus(update.Status)
		if statusErr == nil && status != StatusDone && status != StatusReady && status != StatusReview && (status != StatusPaused || update.Kind == "turn.interrupted") {
			if status == StatusCompleted {
				if evidenceErr := executionEvidence(*item); evidenceErr != nil {
					status = StatusBlocked
					item.LastError = evidenceErr.Error()
					item.ProgressNote = "本轮已结束，但需求验收证据不完整：" + evidenceErr.Error()
					item.CurrentAction = "等待补充证据或继续未完成步骤"
					eventKind = "completion.incomplete"
				} else {
					item.CompletedAt = service.Now()
					item.ProgressNote, item.CurrentAction, item.NextAction = "执行产物已齐全，等待独立 Review", "等待 Review", "检查真实改动与验证结果"
					item.Progress = 92
				}
			}
			if status == item.Status || Transition(item.Status, status) == nil {
				item.Status = status
			}
		}
	}
	if update.Kind == "turn.started" && item.Status == StatusQueued {
		item.Status = StatusRunning
	}
	// Suppress repeated generic heartbeats; semantic tool/step events stay auditable.
	if eventKind == "progress" && !stepChanged && beforeNote == item.ProgressNote && beforeAction == item.CurrentAction && beforeStatus == item.Status && beforeProgress == item.Progress {
		return nil
	}
	item.UpdatedAt = service.Now()
	message := strings.TrimSpace(update.Note)
	if message == "" {
		message = item.CurrentAction
	}
	if eventKind == "completion.incomplete" {
		message = item.ProgressNote
	}
	if strings.HasPrefix(eventKind, "step.") && eventStep >= 0 {
		message = fmt.Sprintf("步骤 %d · %s", eventStep+1, message)
		if update.OutputSummary != "" {
			message += "\n产出：" + truncateRunes(update.OutputSummary, ProgressSummaryLimit)
		}
		if update.BlockedReason != "" {
			message += "\n阻塞：" + update.BlockedReason
		}
	}
	if delivered > 0 {
		message += fmt.Sprintf("\n本执行轮次已接收 %d 条补充/纠偏，落实情况见步骤产出", delivered)
	}
	actor := strings.TrimSpace(update.Actor)
	if actor == "" {
		actor = "runtime"
	}
	event := Event{StageRunID: update.StageRunID, TurnID: update.TurnID, ID: service.newID("evt"), RequirementID: item.ID, Kind: eventKind, Message: message,
		At: service.Now(), StepIndex: eventStep, Progress: item.Progress, Revision: item.ExecutionRevision, Actor: actor}
	if eventStep >= 0 && eventStep < len(item.Steps) {
		event.StepStatus = item.Steps[eventStep].Status
	}
	return &event
}

func executionEvidence(item Requirement) error {
	if strings.TrimSpace(item.SessionID) == "" || strings.TrimSpace(item.TurnID) == "" {
		return fmt.Errorf("%w: 缺少真实执行会话或轮次", ErrConflict)
	}
	if len(item.Steps) == 0 {
		return fmt.Errorf("%w: 缺少可验收的执行步骤", ErrConflict)
	}
	for index, step := range item.Steps {
		if step.Status != "done" {
			return fmt.Errorf("%w: 步骤 %d 尚未完成：%s", ErrConflict, index+1, step.Text)
		}
		if strings.TrimSpace(step.OutputSummary) == "" || step.CompletedAt == 0 {
			return fmt.Errorf("%w: 步骤 %d 缺少实际产出与完成时间", ErrConflict, index+1)
		}
	}
	return nil
}

package requirements

import (
	"context"
	"fmt"
	"strings"
)

// AddIntervention records an operator instruction without starting work.
// Corrections preserve earlier verified work and snapshot the superseded steps.
func (service *Service) AddIntervention(ctx context.Context, dispatcher Dispatcher, id string, input InterventionInput) (Requirement, error) {
	if i, e := service.store.GetRequirement(ctx, id); e != nil {
		return Requirement{}, e
	} else if i.Workflow != nil {
		return Requirement{}, fmt.Errorf("%w: 请使用阶段重新规划操作", ErrConflict)
	}
	input.RequestID = strings.TrimSpace(input.RequestID)
	message := strings.TrimSpace(input.Message)
	if message == "" || len([]rune(message)) > 20000 {
		return Requirement{}, fmt.Errorf("%w: 补充说明需为1到20000字", ErrInvalid)
	}
	kind := strings.TrimSpace(input.Type)
	if kind == "" {
		kind = "clarify"
	}
	if kind != "clarify" && kind != "correct" && kind != "rework" {
		return Requirement{}, fmt.Errorf("%w: 未知干预类型", ErrInvalid)
	}
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if current.Status == StatusWaiting {
		if _, err = service.Pause(ctx, dispatcher, id); err != nil {
			return Requirement{}, err
		}
	}
	unlock := service.lockExecution(id)
	defer unlock()
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err = service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if input.RequestID != "" {
		for _, existing := range current.Interventions {
			if existing.RequestID == input.RequestID {
				return current, nil
			}
		}
	}
	switch current.Status {
	case StatusPaused, StatusReview, StatusCompleted, StatusBlocked:
	case StatusReady, StatusIdea:
		if current.SessionID == "" {
			return Requirement{}, fmt.Errorf("%w: 未执行需求请直接编辑", ErrConflict)
		}
	default:
		return Requirement{}, fmt.Errorf("%w: 请先暂停执行，再补充或纠偏", ErrConflict)
	}
	target := input.TargetStepIndex
	if target < -1 || target >= len(current.Steps) {
		return Requirement{}, fmt.Errorf("%w: 目标步骤不存在", ErrInvalid)
	}
	if (kind == "correct" || kind == "rework") && target < 0 {
		target = current.CurrentStepIndex
		if target < 0 || target >= len(current.Steps) {
			target = 0
		}
		if len(current.Steps) == 0 {
			return Requirement{}, fmt.Errorf("%w: 请先拆解步骤再指定返工", ErrInvalid)
		}
	}
	oldRevision := current.ExecutionRevision
	if oldRevision < 1 {
		oldRevision = 1
	}
	intervention := Intervention{
		ID: service.newID("int"), RequestID: strings.TrimSpace(input.RequestID),
		Type: kind, Message: message, TargetStepIndex: target, Status: "pending",
		CreatedAt: service.Now(), FromRevision: oldRevision, ToRevision: oldRevision, Author: "user",
	}
	current.ExecutionRevision = oldRevision + 1
	current.PendingSourceLoop = ""
	intervention.ToRevision = current.ExecutionRevision
	if kind == "correct" || kind == "rework" {
		intervention.PreviousSteps = append([]Step(nil), current.Steps...)
		current.Steps = append([]Step(nil), current.Steps...)
		intervention.ToRevision = current.ExecutionRevision
		for index := target; index < len(current.Steps); index++ {
			step := &current.Steps[index]
			step.Status = "pending"
			step.StartedAt = 0
			step.CompletedAt = 0
			step.OutputSummary = ""
			step.BlockedReason = ""
		}
		current.CurrentStepIndex = target
		current.Progress = 0
		if len(current.Steps) > 0 {
			current.Progress = StepsDone(current.Steps) * 90 / len(current.Steps)
		}
		current.NextAction = current.Steps[target].Text
	}
	current.Interventions = append(current.Interventions, intervention)
	current.ReviewSnapshot = nil
	current.Publication = nil
	current.ReviewedCommitSHA = ""
	current.ReviewedCommitMode = ""
	current.ReviewSummary = ""
	current.ReviewedAt = 0
	current.ReviewedRevision = 0
	current.Status = StatusPaused
	current.CurrentAction = "等待用户确认继续"
	current.ProgressNote = "已保存补充/纠偏，继续后交给执行会话处理"
	current.LastError = ""
	current.CommitError = ""
	current.UpdatedAt = service.Now()
	eventKind := "guidance.added"
	if kind != "clarify" {
		eventKind = "correction.requested"
	}
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: eventKind, Message: message,
		At: service.Now(), StepIndex: target, Revision: current.ExecutionRevision, Actor: "user", Progress: current.Progress}
	if err := service.store.SaveRequirementWithEvent(ctx, current, event); err != nil {
		return Requirement{}, err
	}
	service.clearLoopMessage(id)
	service.Notify()
	return current, nil
}

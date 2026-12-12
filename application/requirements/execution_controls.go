package requirements

import (
	"context"
	"fmt"
	"strings"
)

type executionRestorer interface {
	Restore(context.Context, Requirement) error
}

func (service *Service) Pause(ctx context.Context, dispatcher Dispatcher, id string) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	if i, e := service.store.GetRequirement(ctx, id); e != nil {
		return Requirement{}, e
	} else if i.Workflow != nil {
		return Requirement{}, fmt.Errorf("%w: 请指定当前阶段运行 ID 控制工作流", ErrConflict)
	}
	return service.pauseExecution(ctx, dispatcher, id)
}

func (service *Service) pauseExecution(ctx context.Context, dispatcher Dispatcher, id string) (Requirement, error) {
	pausable, ok := dispatcher.(PausableDispatcher)
	if !ok {
		return Requirement{}, fmt.Errorf("%w: 当前执行器不支持暂停/继续", ErrUnavailable)
	}
	service.submitMu.Lock()
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if current.Status == StatusPaused && strings.TrimSpace(current.SessionID) == "" {
		service.submitMu.Unlock()
		return current, nil
	}
	if !current.IsActive() || strings.TrimSpace(current.SessionID) == "" {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 当前没有可暂停的执行会话", ErrConflict)
	}
	previous := current
	current.PendingSourceLoop = ""
	current.Status, current.ProgressNote = StatusPaused, "正在中断本轮执行，保留已完成步骤"
	current.CurrentAction, current.UpdatedAt = "正在暂停", service.Now()
	if err := service.store.SaveRequirement(ctx, current); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	service.submitMu.Unlock()
	service.Notify()
	if restorer, ok := dispatcher.(executionRestorer); ok {
		err = restorer.Restore(ctx, previous)
	}
	if err == nil {
		err = pausable.Pause(ctx, current.SessionID)
	}
	persistCtx := context.WithoutCancel(ctx)
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	latest, readErr := service.store.GetRequirement(persistCtx, id)
	if readErr != nil {
		return Requirement{}, readErr
	}
	if err != nil {
		if latest.Status == StatusPaused {
			latest.Status, latest.CurrentAction = previous.Status, previous.CurrentAction
			latest.ProgressNote, latest.LastError = "暂停失败，原执行状态保留", err.Error()
			latest.UpdatedAt = service.Now()
			_ = service.store.SaveRequirement(persistCtx, latest)
		}
		service.appendEvent(persistCtx, id, "pause.failed", err.Error())
		service.Notify()
		return latest, fmt.Errorf("%w: 暂停失败: %v", ErrUnavailable, err)
	}
	if latest.Status == StatusPaused {
		latest.ProgressNote, latest.CurrentAction, latest.LastError = "已暂停，可补充说明或选择步骤纠偏", "等待用户继续或纠偏", ""
		latest.UpdatedAt = service.Now()
		if err := service.store.SaveRequirement(persistCtx, latest); err != nil {
			return Requirement{}, err
		}
	}
	pauseMessage := "已暂停，执行会话与已有产物保留；尚无当前步骤报告"
	if latest.CurrentStepIndex >= 0 {
		pauseMessage = fmt.Sprintf("已暂停于步骤 %d，执行会话与已有产物保留", latest.CurrentStepIndex+1)
	}
	service.appendEvent(persistCtx, id, "paused", pauseMessage)
	service.Notify()
	return latest, nil
}

func (service *Service) Resume(ctx context.Context, dispatcher Dispatcher, id string) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	if i, e := service.store.GetRequirement(ctx, id); e != nil {
		return Requirement{}, e
	} else if i.Workflow != nil {
		return Requirement{}, fmt.Errorf("%w: 请指定当前阶段运行 ID 控制工作流", ErrConflict)
	}
	return service.resumeExecution(ctx, dispatcher, id)
}

func (service *Service) resumeExecution(ctx context.Context, dispatcher Dispatcher, id string) (Requirement, error) {
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if current.Status != StatusPaused {
		return Requirement{}, fmt.Errorf("%w: 只有已暂停的需求才能继续", ErrConflict)
	}
	if current.SessionID == "" {
		return service.startExecution(ctx, dispatcher, id, "", "", "", true)
	}
	pausable, ok := dispatcher.(PausableDispatcher)
	if !ok {
		return Requirement{}, fmt.Errorf("%w: 当前执行器不支持继续", ErrUnavailable)
	}
	sources, err := service.inspectDependencySources(ctx, current)
	if err != nil {
		return Requirement{}, err
	}
	before := current
	service.submitMu.Lock()
	current, err = service.store.GetRequirement(ctx, id)
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if current.Status != StatusPaused || current.SessionID != before.SessionID || current.TurnID != before.TurnID || current.ExecutionRevision != before.ExecutionRevision || current.PendingSourceLoop != before.PendingSourceLoop {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 待继续的会话或修订已变化", ErrConflict)
	}
	settings, err := service.store.GetSchedulerSettings(ctx)
	if err == nil {
		err = service.ensureExecutionCapacity(ctx, current, settings)
	}
	if err == nil {
		err = sources.verify(ctx, service, current)
	}
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if current.PendingSourceLoop != "" {
		if !current.RequirePublishedDeps || current.Mode != ModeLoop || current.PendingSourceLoop != loopCompletionID(current) {
			service.submitMu.Unlock()
			return Requirement{}, fmt.Errorf("%w: 待续跑的原循环已变化", ErrConflict)
		}
		current.PendingSourceLoop = ""
		current.LoopCount++
		current.ExecutionRevision++
	}
	prompt, err := service.buildExecutionPrompt(ctx, current)
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	previousTurn := current.TurnID
	current.Status, current.ProgressNote, current.LastError = StatusRunning, "正在把最新需求与纠偏送入原会话", ""
	current.CurrentAction, current.UpdatedAt = "正在继续", service.Now()
	if err := service.store.SaveRequirement(ctx, current); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	service.appendEvent(ctx, id, "resume.requested", fmt.Sprintf("继续执行修订 %d；保留已确认步骤及原账号", current.ExecutionRevision))
	service.submitMu.Unlock()
	service.Notify()
	err = pausable.Resume(ctx, ResumeRequest{
		RequirementID: id, SessionID: current.SessionID, Prompt: prompt,
		Model: current.AssignedModel, Effort: current.AssignedEffort, ServiceTier: current.AssignedServiceTier,
		Steps: append([]Step(nil), current.Steps...), ServerProfileID: current.AssignedServerProfileID,
		WorkspaceKind: current.WorkspaceKind, PreviousTurnID: previousTurn,
	})
	persistCtx := context.WithoutCancel(ctx)
	if err != nil {
		service.submitMu.Lock()
		latest, readErr := service.store.GetRequirement(persistCtx, id)
		if readErr == nil && latest.Status == StatusRunning && latest.TurnID == previousTurn {
			latest.Status, latest.LastError = StatusPaused, err.Error()
			latest.ProgressNote, latest.CurrentAction = "继续失败，纠偏和执行上下文已保留", "等待重试继续"
			latest.UpdatedAt = service.Now()
			_ = service.store.SaveRequirement(persistCtx, latest)
		}
		service.appendEvent(persistCtx, id, "resume.failed", err.Error())
		service.submitMu.Unlock()
		service.Notify()
		return latest, fmt.Errorf("%w: 继续失败: %v", ErrUnavailable, err)
	}
	service.appendEvent(persistCtx, id, "resumed", fmt.Sprintf("修订 %d 的继续请求已接受，等待真实执行事件确认", current.ExecutionRevision))
	service.Notify()
	return service.store.GetRequirement(persistCtx, id)
}

// Cancel stops work and removes it from automatic scheduling. It retains the
// evidence/session identity so cancellation cannot erase the audit trail.
func (service *Service) Cancel(ctx context.Context, dispatcher Dispatcher, id string) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	if i, e := service.store.GetRequirement(ctx, id); e != nil {
		return Requirement{}, e
	} else if i.Workflow != nil {
		return Requirement{}, fmt.Errorf("%w: 请指定当前阶段运行 ID 控制工作流", ErrConflict)
	}
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if !current.IsActive() {
		return Requirement{}, fmt.Errorf("%w: 当前没有执行中任务", ErrConflict)
	}
	if _, err := service.pauseExecution(ctx, dispatcher, id); err != nil {
		return Requirement{}, err
	}
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err = service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	current.Status, current.CurrentAction = StatusIdea, "已取消，等待重新确认需求"
	current.ProgressNote, current.UpdatedAt = "已取消；不会自动重新调度，原步骤和产物保留", service.Now()
	service.clearLoopMessage(id)
	if err := service.store.SaveRequirement(ctx, current); err != nil {
		return Requirement{}, err
	}
	service.appendEvent(ctx, id, "canceled", current.ProgressNote)
	service.Notify()
	return current, nil
}

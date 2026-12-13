package requirements

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// lockExecution serializes controls for one requirement; runtime callbacks use
// submitMu separately and never wait for a network command held by this lock.
func (service *Service) lockExecution(id string) func() {
	value, _ := service.executionLocks.LoadOrStore(id, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (service *Service) Dispatch(ctx context.Context, dispatcher Dispatcher, id, workspacePath, workspaceLabel, workspaceKind string) (Requirement, error) {
	return service.dispatch(ctx, dispatcher, id, workspacePath, workspaceLabel, workspaceKind, nil)
}

// DispatchScheduled distinguishes a scheduler scan from an explicit operator
// action. Never turn an old scan into a claim on a different revision.
func (service *Service) DispatchScheduled(ctx context.Context, dispatcher Dispatcher, scanned Requirement) (Requirement, error) {
	return service.dispatch(ctx, dispatcher, scanned.ID, scanned.WorkspacePath, scanned.WorkspaceLabel, scanned.WorkspaceKind, &scanned)
}

// Compare the persisted dispatch identity, not transient board projections.
// A workflow can be attached to a ready card without changing its revision.
func sameDispatchSnapshot(a, b Requirement) bool {
	return a.ID == b.ID && a.Status == b.Status && a.UpdatedAt == b.UpdatedAt &&
		a.ExecutionRevision == b.ExecutionRevision && a.ActiveStageRunID == b.ActiveStageRunID &&
		a.SessionID == b.SessionID && a.TurnID == b.TurnID &&
		a.WorkspacePath == b.WorkspacePath && a.WorkspaceKind == b.WorkspaceKind &&
		(a.Workflow == b.Workflow || a.Workflow != nil && b.Workflow != nil && *a.Workflow == *b.Workflow)
}

func (service *Service) dispatch(ctx context.Context, dispatcher Dispatcher, id, workspacePath, workspaceLabel, workspaceKind string, scanned *Requirement) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if scanned != nil && (item.Status != StatusReady || !sameDispatchSnapshot(item, *scanned)) {
		return Requirement{}, fmt.Errorf("%w: 调度扫描后需求已变化", ErrConflict)
	}
	if item.Workflow != nil {
		return service.startNextStage(ctx, item, workspacePath, workspaceKind, scanned != nil)
	}
	return service.startExecution(ctx, dispatcher, item, workspacePath, workspaceLabel, workspaceKind, false, scanned != nil)
}

// startExecution claims capacity under the same lock as all progress/state writes.
// The provider call runs outside the lock so synchronous runtime events can persist.
func (service *Service) startExecution(ctx context.Context, dispatcher Dispatcher, expected Requirement, workspacePath, workspaceLabel, workspaceKind string, resume, scheduled bool) (Requirement, error) {
	id := expected.ID
	if dispatcher == nil {
		return Requirement{}, fmt.Errorf("%w: 执行器未配置", ErrUnavailable)
	}
	path, err := NormalizeWorkspacePath(workspacePath)
	if err != nil {
		return Requirement{}, err
	}
	checked, err := service.verifyWorkspaceBeforeStart(ctx, expected, path, workspaceKind, resume)
	if err != nil {
		return Requirement{}, err
	}
	sources, err := service.inspectDependencySources(ctx, checked.item)
	if err != nil {
		return Requirement{}, err
	}
	service.submitMu.Lock()
	requirement, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if requirement.Workflow != nil || !sameDispatchSnapshot(requirement, expected) {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 核对工作区时需求已变化，请重试", ErrConflict)
	}
	if err := service.checkWorkspaceBaselineStillCurrent(ctx, checked); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if requirement.Status != StatusReady && !(resume && requirement.Status == StatusPaused && requirement.SessionID == "") {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 只有待排期需求或缺少会话的已暂停需求可以启动", ErrConflict)
	}
	if !resume && requirement.SessionID != "" {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 已执行需求请纠偏后继续原会话", ErrConflict)
	}
	if path != "" {
		requirement.WorkspacePath = path
	}
	if label := strings.TrimSpace(workspaceLabel); label != "" {
		requirement.WorkspaceLabel = label
	}
	if kind := strings.TrimSpace(workspaceKind); kind != "" {
		requirement.WorkspaceKind = kind
	}
	if requirement.WorkspacePath == "" || len(requirement.Steps) == 0 {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 执行前必须绑定工作区并拆解可验收步骤", ErrInvalid)
	}
	settings, err := service.store.GetSchedulerSettings(ctx)
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	settings = settings.Normalized()
	if scheduled && !settings.Enabled {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 自动调度已关闭", ErrConflict)
	}
	// A resumed revision must keep its recorded identity, even if defaults changed.
	if resume && requirement.AssignedProvider != "" {
		settings.Provider, settings.Model = requirement.AssignedProvider, requirement.AssignedModel
		settings.AccountRef, settings.ReasoningEffort = requirement.AssignedAccountRef, requirement.AssignedEffort
		settings.ServiceTier = requirement.AssignedServiceTier
		settings.ServerProfileID, settings.ServerLabel = requirement.AssignedServerProfileID, requirement.AssignedServerLabel
	}
	if settings.Provider == "" || settings.Model == "" {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 请配置执行账号和模型", ErrInvalid)
	}
	if err := service.ensureExecutionCapacity(ctx, requirement, settings); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if err := sources.verify(ctx, service, requirement); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	if requirement.ExecutionRevision < 1 {
		requirement.ExecutionRevision = 1
	}
	prompt, err := service.buildExecutionPrompt(ctx, requirement)
	if err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	now := service.Now()
	requirement.Status, requirement.ProgressNote = StatusQueued, "已领取，正在建立执行会话"
	requirement.CurrentAction, requirement.LastError = "正在建立执行会话", ""
	requirement.SessionID, requirement.TurnID = "", ""
	requirement.AssignedProvider, requirement.AssignedHarness = settings.Provider, settings.Provider
	requirement.AssignedExecution = ""
	if settings.AccountRef == "gateway" {
		requirement.AssignedExecution = ExecutionGateway
	} else if settings.AccountRef != "" {
		requirement.AssignedExecution = ExecutionNative
	}
	requirement.AssignedServerProfileID, requirement.AssignedServerLabel = settings.ServerProfileID, settings.ServerLabel
	requirement.AssignedAccountRef, requirement.AssignedModel = settings.AccountRef, settings.Model
	requirement.AssignedEffort, requirement.AssignedServiceTier = settings.ReasoningEffort, settings.ServiceTier
	requirement.AssignedAt, requirement.UpdatedAt = now, now
	requirement.Progress = executionProgress(requirement.Steps)
	if err := service.store.SaveRequirement(ctx, requirement); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	service.appendEvent(ctx, id, "queued", "已领取需求，等待真实执行会话")
	service.submitMu.Unlock()
	service.Notify()
	handle, startErr := dispatcher.Start(ctx, WorkRequest{
		RequirementID: id, Title: requirement.Title, Prompt: prompt, Mode: requirement.Mode,
		WorkspacePath: requirement.WorkspacePath, WorkspaceLabel: requirement.WorkspaceLabel, WorkspaceKind: requirement.WorkspaceKind,
		ServerProfileID: settings.ServerProfileID, Provider: settings.Provider, Model: settings.Model,
		AccountRef: settings.AccountRef, Effort: settings.ReasoningEffort, ServiceTier: settings.ServiceTier,
		GoalObjective: requirement.GoalObjective(), Steps: append([]Step(nil), requirement.Steps...),
	})
	if startErr == nil && strings.TrimSpace(handle.SessionID) == "" {
		startErr = fmt.Errorf("执行器没有返回会话 ID")
	}
	if startErr == nil && settings.AccountRef != "" && settings.AccountRef != "gateway" && handle.Assignment.AccountRef != settings.AccountRef {
		_ = dispatcher.Interrupt(context.WithoutCancel(ctx), handle.SessionID)
		startErr = fmt.Errorf("实际执行账号与指定账号不一致，已停止")
	}
	persistCtx := context.WithoutCancel(ctx)
	service.submitMu.Lock()
	if startErr != nil {
		current, readErr := service.store.GetRequirement(persistCtx, id)
		if readErr == nil {
			if current.Status == StatusQueued || current.Status == StatusRunning {
				current.Status, current.LastError = StatusBlocked, startErr.Error()
				current.ProgressNote, current.CurrentAction = "启动失败，请处理后重试", "启动失败"
				current.UpdatedAt = service.Now()
				_ = service.store.SaveRequirement(persistCtx, current)
			}
			requirement = current
		}
		service.appendEvent(persistCtx, id, "dispatch.failed", startErr.Error())
		service.submitMu.Unlock()
		service.Notify()
		return requirement, fmt.Errorf("%w: %v", ErrUnavailable, startErr)
	}
	attached, attachErr := service.store.AttachWorkSession(persistCtx, id, handle.SessionID, handle.Assignment, now)
	if attachErr == nil {
		service.appendEvent(persistCtx, id, "session.attached", fmt.Sprintf("执行会话已关联 · %s · %s · %s · %s", attached.AssignedProvider, attached.AssignedModel, attached.AssignedEffort, attached.AssignedServiceTier))
	}
	service.submitMu.Unlock()
	if attachErr != nil {
		_ = dispatcher.Interrupt(persistCtx, handle.SessionID)
		return Requirement{}, attachErr
	}
	service.Notify()
	return service.store.GetRequirement(persistCtx, id)
}

func executionProgress(steps []Step) int {
	if len(steps) == 0 {
		return 0
	}
	return StepsDone(steps) * 90 / len(steps)
}

// ExecutionInFlight distinguishes a live Start/control call from a claim left
// behind by a crashed process. It never waits for the active call.
func (service *Service) ExecutionInFlight(id string) bool {
	value, ok := service.executionLocks.Load(id)
	if !ok {
		return false
	}
	mu := value.(*sync.Mutex)
	if !mu.TryLock() {
		return true
	}
	mu.Unlock()
	return false
}

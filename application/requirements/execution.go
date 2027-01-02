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
	value, _ := service.executionLocks.LoadOrStore(strings.TrimSpace(id), &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// DispatchInput describes the card the operator saw, not a new execution target.
// A workflow pins its own accounts. A plain card uses the board's scheduler settings.
type DispatchInput struct {
	ExpectedUpdatedAt         int64  `json:"expectedUpdatedAt"`
	ExpectedSettingsUpdatedAt int64  `json:"expectedSettingsUpdatedAt"`
	WorkspacePath             string `json:"workspacePath"`
	WorkspaceLabel            string `json:"workspaceLabel"`
	WorkspaceKind             string `json:"workspaceKind"`
}

func (service *Service) Dispatch(ctx context.Context, dispatcher Dispatcher, id string, input DispatchInput) (Requirement, error) {
	return service.dispatch(ctx, dispatcher, id, input, nil)
}

// DispatchScheduled uses the scheduler's own scan, never a manual claim.
func (service *Service) DispatchScheduled(ctx context.Context, dispatcher Dispatcher, scanned Requirement) (Requirement, error) {
	return service.dispatch(ctx, dispatcher, scanned.ID, DispatchInput{}, &scanned)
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

// Report a stale card consistently even if it changed during workspace I/O.
func dispatchConflict(current, expected Requirement, reason string) error {
	if current.UpdatedAt != expected.UpdatedAt {
		return ErrEditConflict
	}
	return fmt.Errorf("%w: %s", ErrConflict, reason)
}

func (service *Service) dispatch(ctx context.Context, dispatcher Dispatcher, id string, input DispatchInput, scanned *Requirement) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if scanned != nil {
		if item.Status != StatusReady || !sameDispatchSnapshot(item, *scanned) {
			return Requirement{}, fmt.Errorf("%w: 调度扫描后需求已变化", ErrConflict)
		}
	} else {
		if input.ExpectedUpdatedAt <= 0 || item.UpdatedAt != input.ExpectedUpdatedAt {
			return Requirement{}, ErrEditConflict
		}
		// Older callers may also send the Work selection. Never rebind on start.
		if input.WorkspacePath != "" && input.WorkspacePath != item.WorkspacePath ||
			input.WorkspaceKind != "" && input.WorkspaceKind != item.WorkspaceKind ||
			input.WorkspaceLabel != "" && input.WorkspaceLabel != item.WorkspaceLabel {
			return Requirement{}, fmt.Errorf("%w: 工作区不一致，请先保存需求再启动", ErrConflict)
		}
	}
	if item.Workflow != nil {
		return service.startNextStage(ctx, item, scanned != nil)
	}
	return service.startExecution(ctx, dispatcher, item, false, scanned != nil, input.ExpectedSettingsUpdatedAt)
}

// startExecution claims capacity under the same lock as all progress/state writes.
// The provider call runs outside the lock so synchronous runtime events can persist.
func (service *Service) startExecution(ctx context.Context, dispatcher Dispatcher, expected Requirement, resume, scheduled bool, settingsVersion int64) (Requirement, error) {
	id := expected.ID
	if dispatcher == nil {
		return Requirement{}, fmt.Errorf("%w: 执行器未配置", ErrUnavailable)
	}
	if !scheduled && !resume && settingsVersion <= 0 {
		return Requirement{}, fmt.Errorf("%w: 缺少调度配置版本，请保存执行配置并刷新后再启动", ErrConflict)
	}
	checked, err := service.verifyWorkspaceBeforeStart(ctx, expected, resume, settingsVersion)
	if err != nil {
		return Requirement{}, err
	}
	sources, err := service.inspectDependencySources(ctx, expected)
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
		return Requirement{}, dispatchConflict(requirement, expected, "核对工作区时需求已变化，请重试")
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
	if requirement.WorkspacePath == "" || len(requirement.Steps) == 0 {
		service.submitMu.Unlock()
		return Requirement{}, fmt.Errorf("%w: 执行前必须绑定工作区并拆解可验收步骤", ErrInvalid)
	}
	settings, err := service.startSettings(ctx, settingsVersion)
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
	} else if !resume && settings.Orchestration != nil && settings.Orchestration.Mode == OrchestrationModeCustom {
		profile := settings.Orchestration.ActiveProfile()
		if orch, ok := profile.Agents["orchestrator"]; ok && orch.Enabled {
			if settings.Model == "" && strings.TrimSpace(orch.Model) != "" {
				settings.Model = strings.TrimSpace(orch.Model)
				if settings.ReasoningEffort == "" && SupportsIndependentEffort(settings.Provider) {
					settings.ReasoningEffort = strings.ToLower(strings.TrimSpace(orch.Effort))
				}
			}
			if settings.ServiceTier == "" && profile.Scheduler.Speed == "fast" && SupportsIndependentEffort(settings.Provider) {
				settings.ServiceTier = "fast"
			}
		}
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
	if settings.Orchestration != nil && settings.Orchestration.Mode == OrchestrationModeCustom {
		profile := settings.Orchestration.ActiveProfile()
		if block := FormatOrchestrationPrompt(settings.Orchestration.Mode, profile); block != "" {
			prompt += block
		}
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
	requirement.AssignedAt, requirement.UpdatedAt = now, max(now, expected.UpdatedAt+1)
	requirement.Progress = executionProgress(requirement.Steps)
	event := service.cardEvent(requirement, "queued", "已领取需求，等待真实执行会话", requirement.UpdatedAt)
	if err := service.store.SaveRequirementEdit(ctx, requirement, expected.UpdatedAt, event); err != nil {
		service.submitMu.Unlock()
		return Requirement{}, err
	}
	service.submitMu.Unlock()
	service.Notify()
	handle, startErr := dispatcher.Start(ctx, WorkRequest{
		RequirementID: id, Title: requirement.Title, Prompt: prompt, Mode: requirement.Mode,
		WorkspacePath: requirement.WorkspacePath, WorkspaceLabel: requirement.WorkspaceLabel, WorkspaceKind: requirement.WorkspaceKind,
		ServerProfileID: settings.ServerProfileID, Provider: settings.Provider, Model: settings.Model,
		AccountRef: settings.AccountRef, Effort: settings.ReasoningEffort, ServiceTier: settings.ServiceTier,
		GoalObjective: requirement.GoalObjective(), Steps: append([]Step(nil), requirement.Steps...),
		Orchestration: settings.Orchestration,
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
	value, ok := service.executionLocks.Load(strings.TrimSpace(id))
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

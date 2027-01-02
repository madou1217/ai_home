package requirements

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Service 是需求管理的应用服务：所有写操作在这里校验状态机与工作区约束。
type Service struct {
	stageRuntime    StageRuntime
	liveStageTurns  sync.Map
	store           Store
	model           ModelClient
	submitter       Submitter
	embeddedEfforts func(context.Context) map[string]string
	clock           func() time.Time
	newID           func(prefix string) string
	submitMu        sync.Mutex
	budget          atomic.Pointer[parallelBudget]
	executionLocks  sync.Map

	subscribersMu sync.Mutex
	subscribers   map[int]chan struct{}
	nextSubID     int

	// lastLoopMessage 用于发现“连续两轮回复完全相同”的空转，自动停止循环。
	loopMu          sync.Mutex
	lastLoopMessage map[string]string
}

// Snapshot 是页面一次加载所需的完整读模型。
type Snapshot struct {
	Requirements []Requirement     `json:"requirements"`
	Settings     SchedulerSettings `json:"settings"`
	GeneratedAt  int64             `json:"generatedAt"`
}

// NewService 创建需求应用服务。
func NewService(store Store, model ModelClient, clock func() time.Time) *Service {
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store:           store,
		model:           model,
		clock:           clock,
		newID:           defaultNewID,
		subscribers:     map[int]chan struct{}{},
		lastLoopMessage: map[string]string{},
	}
}

func defaultNewID(prefix string) string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(buf)
}

// Now 返回服务时钟的毫秒时间戳。
func (service *Service) Now() int64 { return NowMillis(service.clock) }

// A standalone status read needs card state and settings, not account checks,
// board actions or sorting. The SQLite store reads both in one read transaction.
type schedulerSnapshotStore interface {
	ReadSchedulerSnapshot(context.Context) (Snapshot, error)
}

func (service *Service) SchedulerSnapshot(ctx context.Context) (Snapshot, error) {
	var snapshot Snapshot
	var err error
	if reader, ok := service.store.(schedulerSnapshotStore); ok {
		snapshot, err = reader.ReadSchedulerSnapshot(ctx)
	} else {
		snapshot.Requirements, err = service.store.ListRequirements(ctx)
		if err == nil {
			snapshot.Settings, err = service.store.GetSchedulerSettings(ctx)
		}
	}
	if err != nil || ctx.Err() != nil {
		return Snapshot{}, fmt.Errorf("%w: 无法读取需求及调度配置，请刷新看板核对", ErrUnavailable)
	}
	snapshot.Settings = snapshot.Settings.Normalized()
	return snapshot, nil
}

// List 返回页面快照。读路径不调用模型、不启动进程。
func (service *Service) List(ctx context.Context) (Snapshot, error) {
	snapshot, err := service.SchedulerSnapshot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	SortRequirements(snapshot.Requirements)
	service.projectBoardActions(ctx, snapshot.Requirements)
	snapshot.GeneratedAt = service.Now()
	return snapshot, nil
}

// CreateRequirement 创建需求；默认是 idea，不会自动进入调度。
func (service *Service) CreateRequirement(ctx context.Context, requirement Requirement) (Requirement, error) {
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	requirement.Title = strings.TrimSpace(requirement.Title)
	if requirement.Title == "" {
		return Requirement{}, fmt.Errorf("%w: 需求标题不能为空", ErrInvalid)
	}
	mode, err := NormalizeMode(requirement.Mode)
	if err != nil {
		return Requirement{}, err
	}
	requirement.Mode = mode
	status := strings.TrimSpace(requirement.Status)
	if status == "" {
		status = StatusIdea
	}
	status, err = NormalizeStatus(status)
	if err != nil {
		return Requirement{}, err
	}
	if status != StatusIdea && status != StatusReady {
		return Requirement{}, fmt.Errorf("%w: 新需求只能是待确认或待排期，完成状态必须来自真实执行与 Review", ErrInvalid)
	}
	requirement.Status = status
	requirement.Priority = NormalizePriority(requirement.Priority)
	workspacePath, err := NormalizeWorkspacePath(requirement.WorkspacePath)
	if err != nil {
		return Requirement{}, err
	}
	requirement.WorkspacePath = workspacePath
	requirement.WorkspaceLabel = strings.TrimSpace(requirement.WorkspaceLabel)
	requirement.WorkspaceKind = strings.TrimSpace(requirement.WorkspaceKind)
	if requirement.Status == StatusReady && requirement.WorkspacePath == "" {
		return Requirement{}, fmt.Errorf("%w: 进入排期前必须在 Work 中绑定工作区路径", ErrInvalid)
	}
	if requirement.Workflow != nil && requirement.Status == StatusReady && len(requirement.Steps) == 0 {
		return Requirement{}, fmt.Errorf("%w: 阶段排期前需至少一条验收步骤", ErrInvalid)
	}
	if requirement.Status == StatusReady && requirement.Description == "" && len(requirement.Steps) == 0 {
		return Requirement{}, fmt.Errorf("%w: 进入排期前需要描述或已拆解步骤", ErrInvalid)
	}
	existing, err := service.store.ListRequirements(ctx)
	if err != nil {
		return Requirement{}, err
	}
	if err := checkWorktreeReservation(existing, requirement.WorkspacePath); err != nil {
		return Requirement{}, err
	}
	maxPosition := 0
	for _, item := range existing {
		if item.Position > maxPosition {
			maxPosition = item.Position
		}
	}
	now := service.Now()
	requirement.ID = strings.TrimSpace(requirement.ID)
	if requirement.ID == "" {
		requirement.ID = service.newID("req")
	}
	for _, item := range existing {
		if item.ID == requirement.ID {
			return Requirement{}, fmt.Errorf("%w: 需求 ID 已存在", ErrConflict)
		}
	}
	if err := service.prepareDependencies(ctx, &requirement); err != nil {
		return Requirement{}, err
	}
	if err := validateWorkflow(requirement.Workflow, requirement.WorkspaceKind); err != nil {
		return Requirement{}, err
	}
	requirement = Requirement{
		Workflow: requirement.Workflow,
		ID:       requirement.ID, Title: requirement.Title, Description: requirement.Description, Status: requirement.Status,
		Priority: requirement.Priority, Mode: requirement.Mode, Parallel: requirement.Parallel, Source: requirement.Source,
		WorkspacePath: requirement.WorkspacePath, WorkspaceLabel: requirement.WorkspaceLabel, WorkspaceKind: requirement.WorkspaceKind,
		DependsOn: requirement.DependsOn, RequirePublishedDeps: requirement.RequirePublishedDeps, Steps: requirement.Steps,
	}
	requirement.Position = maxPosition + 1
	requirement.Steps = normalizeSteps(requirement.Steps)
	for i := range requirement.Steps {
		old := requirement.Steps[i]
		requirement.Steps[i] = Step{ID: old.ID, Index: i, Text: old.Text, Status: "pending", InputSummary: old.InputSummary}
	}
	requirement.CurrentStepIndex = -1
	if requirement.ExecutionRevision <= 0 {
		requirement.ExecutionRevision = 1
	}
	if len(requirement.Steps) > 0 {
		requirement.NextAction = requirement.Steps[0].Text
	}
	requirement.Source = strings.TrimSpace(requirement.Source)
	if requirement.Source == "" {
		requirement.Source = "manual"
	}
	requirement.CreatedAt = now
	requirement.UpdatedAt = now
	if requirement.Status == StatusReady {
		requirement.Progress = 0
	}
	if requirement.Status == StatusDone {
		requirement.Progress = 100
		requirement.CompletedAt = now
	}
	if err := service.store.SaveRequirement(ctx, requirement); err != nil {
		return Requirement{}, err
	}
	service.appendEvent(ctx, requirement.ID, "created", "创建需求")
	service.Notify()
	return requirement, nil
}

// UpdateRequirement 局部更新需求，并校验确认与工作区绑定。
func (service *Service) UpdateRequirement(ctx context.Context, id string, patch RequirementPatch) (Requirement, error) {
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if patch.ExpectedUpdatedAt <= 0 || current.UpdatedAt != patch.ExpectedUpdatedAt {
		return Requirement{}, ErrEditConflict
	}
	next := current
	if len(patch.Workflow) > 0 {
		if current.ActiveStageRunID != "" || current.SessionID != "" || current.StartedAt != 0 || current.AssignedAt != 0 || current.Status != StatusIdea && current.Status != StatusReady {
			return Requirement{}, fmt.Errorf("%w: 执行后不能更换阶段配置", ErrConflict)
		}
		var config *WorkflowConfig
		if err := json.Unmarshal(patch.Workflow, &config); err != nil {
			return Requirement{}, fmt.Errorf("%w: 阶段配置格式无效", ErrInvalid)
		}
		next.Workflow = config
	}
	if current.ActiveStageRunID != "" && (patch.Description != nil || patch.Steps != nil || patch.Mode != nil || patch.WorkspaceKind != nil || patch.WorkspacePath != nil || patch.DependsOn != nil || patch.Title != nil) {
		return Requirement{}, fmt.Errorf("%w: 使用阶段纠偏调整已执行工作流", ErrConflict)
	}
	if current.ActiveStageRunID != "" && patch.Status != nil && *patch.Status != current.Status && !(*patch.Status == StatusArchived && (current.Status == StatusDone || current.Status == StatusBlocked)) {
		return Requirement{}, fmt.Errorf("%w: 请使用阶段专用操作", ErrConflict)
	}
	if current.SessionID != "" && ((patch.WorkspacePath != nil && strings.TrimSpace(*patch.WorkspacePath) != current.WorkspacePath) || (patch.WorkspaceKind != nil && strings.TrimSpace(*patch.WorkspaceKind) != current.WorkspaceKind)) {
		return Requirement{}, fmt.Errorf("%w: 已执行需求的工作区不能更换；请创建后续需求", ErrConflict)
	}
	if current.SessionID != "" && (patch.Description != nil || patch.Steps != nil || patch.Mode != nil || patch.DependsOn != nil) {
		return Requirement{}, fmt.Errorf("%w: 执行后的需求请通过补充/纠偏修改，保留修订与执行证据", ErrConflict)
	}
	if current.IsActive() && patch.Status != nil && *patch.Status != current.Status {
		return Requirement{}, fmt.Errorf("%w: 执行状态请使用暂停、继续或取消操作", ErrConflict)
	}
	if patch.DependsOn != nil || patch.RequirePublishedDeps != nil {
		if current.ActiveStageRunID != "" || current.SessionID != "" || current.StartedAt != 0 || current.AssignedAt != 0 || current.IsActive() || current.Status == StatusArchived || current.Status == StatusDone {
			return Requirement{}, fmt.Errorf("%w: 执行后不能更换前置依赖或源码交付要求", ErrConflict)
		}
		if patch.DependsOn != nil {
			next.DependsOn = *patch.DependsOn
		}
		if patch.RequirePublishedDeps != nil {
			next.RequirePublishedDeps = *patch.RequirePublishedDeps
		}
		if err := service.prepareDependencies(ctx, &next); err != nil {
			return Requirement{}, err
		}
	}
	if patch.Title != nil {
		next.Title = strings.TrimSpace(*patch.Title)
		if next.Title == "" {
			return Requirement{}, fmt.Errorf("%w: 需求标题不能为空", ErrInvalid)
		}
	}
	if patch.Description != nil {
		next.Description = strings.TrimSpace(*patch.Description)
	}
	if patch.Priority != nil {
		next.Priority = NormalizePriority(*patch.Priority)
	}
	if patch.Position != nil {
		next.Position = *patch.Position
	}
	if patch.Mode != nil {
		mode, err := NormalizeMode(*patch.Mode)
		if err != nil {
			return Requirement{}, err
		}
		next.Mode = mode
	}
	if patch.Parallel != nil {
		if current.StageWorktree() != nil && *patch.Parallel {
			return Requirement{}, fmt.Errorf("%w: 独立工作树不接受共享执行", ErrConflict)
		}
		if current.OutcomePending() && *patch.Parallel != current.Parallel {
			return Requirement{}, fmt.Errorf("%w: 阶段结果待核对，不能变更并行设置", ErrConflict)
		}
		next.Parallel = *patch.Parallel
	}
	if patch.Steps != nil {
		if current.Status == StatusDone {
			return Requirement{}, fmt.Errorf("%w: 已提交需求不能修改验收步骤", ErrConflict)
		}
		next.Steps = normalizeSteps(*patch.Steps)
		for i := range next.Steps {
			step := next.Steps[i]
			next.Steps[i] = Step{ID: step.ID, Index: i, Text: step.Text, Status: "pending", InputSummary: step.InputSummary}
		}
	}
	if patch.WorkspacePath != nil {
		workspacePath, err := NormalizeWorkspacePath(*patch.WorkspacePath)
		if err != nil {
			return Requirement{}, err
		}
		if current.IsActive() && workspacePath != current.WorkspacePath {
			return Requirement{}, fmt.Errorf("%w: 执行中的需求不能切换工作区", ErrConflict)
		}
		if err := service.checkWorktreePath(ctx, current.WorkspacePath, workspacePath); err != nil {
			return Requirement{}, err
		}
		next.WorkspacePath = workspacePath
	}
	if patch.WorkspaceLabel != nil {
		next.WorkspaceLabel = strings.TrimSpace(*patch.WorkspaceLabel)
	}
	if patch.WorkspaceKind != nil {
		next.WorkspaceKind = strings.TrimSpace(*patch.WorkspaceKind)
	}
	if err := validateWorkflow(next.Workflow, next.WorkspaceKind); err != nil {
		return Requirement{}, err
	}
	if patch.Status != nil {
		status, err := NormalizeStatus(*patch.Status)
		if err != nil {
			return Requirement{}, err
		}
		if status != current.Status {
			switch status {
			case StatusQueued, StatusRunning, StatusWaiting, StatusPaused, StatusCompleted, StatusDone:
				return Requirement{}, fmt.Errorf("%w: 该状态必须由执行器或专用工作流产生", ErrConflict)
			case StatusReview:
				if current.Status != StatusCompleted {
					return Requirement{}, fmt.Errorf("%w: 先完成执行再进入 Review", ErrConflict)
				}
				if err := executionEvidence(next); err != nil {
					return Requirement{}, err
				}
				if err := service.loopReviewEvidence(ctx, next); err != nil {
					return Requirement{}, err
				}
			}
		}
		if status == StatusReady && current.SessionID != "" {
			return Requirement{}, fmt.Errorf("%w: 已执行需求请通过纠偏和继续推进，不能重新分配默认账号", ErrConflict)
		}
		if status == StatusReady && next.WorkspacePath == "" {
			return Requirement{}, fmt.Errorf("%w: 进入排期前必须在 Work 中绑定工作区路径", ErrInvalid)
		}
		if status == StatusReady && strings.TrimSpace(next.Description) == "" && len(next.Steps) == 0 {
			return Requirement{}, fmt.Errorf("%w: 进入排期前需要描述或已拆解步骤", ErrInvalid)
		}
		if status == StatusDone && current.Status != StatusDone {
			return Requirement{}, fmt.Errorf("%w: 请在 Review 阶段使用提交操作", ErrConflict)
		}
		if err := Transition(current.Status, status); err != nil {
			return Requirement{}, err
		}
		next.Status = status
		if status == StatusCompleted {
			if next.Progress < 92 {
				next.Progress = 92
			}
			if next.ProgressNote == "" {
				next.ProgressNote = "执行完成，等待进入 Review"
			}
		}
		if status == StatusReview {
			if next.Progress < 95 {
				next.Progress = 95
			}
			next.CommitError = ""
		}
		if status == StatusReady {
			if current.Status == StatusDone || current.Status == StatusArchived {
				return Requirement{}, fmt.Errorf("%w: 已关闭需求请创建后续需求，以保留原提交与依赖凭证", ErrConflict)
			}
			next.Progress = executionProgress(next.Steps)
			next.LastError = ""
			if current.Status != StatusReady && next.ActiveStageRunID == "" {
				resetPendingActions(&next)
			}
		}
	}
	if next.Workflow != nil && next.Status == StatusReady && len(next.Steps) == 0 {
		return Requirement{}, fmt.Errorf("%w: 阶段排期前需至少一条验收步骤", ErrInvalid)
	}
	next.UpdatedAt = max(service.Now(), current.UpdatedAt+1)
	eventKind, eventMessage := editEventSummary(&current, &next)
	event := service.cardEvent(next, eventKind, eventMessage, next.UpdatedAt)
	if err := service.store.SaveRequirementEdit(ctx, next, current.UpdatedAt, event); err != nil {
		return Requirement{}, err
	}
	service.clearLoopMessage(current.ID)
	service.Notify()
	next.displayStageFailure(next.activeRun())
	return next, nil
}

// DeleteRequirement 删除需求。
func (service *Service) DeleteRequirement(ctx context.Context, id string, expectedUpdatedAt int64) error {
	id = strings.TrimSpace(id)
	unlock := service.lockExecution(id)
	defer unlock()
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	requirement, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return err
	}
	if expectedUpdatedAt <= 0 || requirement.UpdatedAt != expectedUpdatedAt {
		return ErrEditConflict
	}
	if requirement.IsActive() {
		return fmt.Errorf("%w: 执行中的需求不能删除，请先取消", ErrConflict)
	}
	if requirement.ActiveStageRunID != "" || requirement.SessionID != "" || requirement.StartedAt != 0 || requirement.AssignedAt != 0 || requirement.CommitSHA != "" || requirement.ReviewedAt != 0 || requirement.ReviewSnapshot != nil || requirement.Publication != nil {
		return fmt.Errorf("%w: 已产生执行或验收记录的需求请归档，保留审计链", ErrConflict)
	}
	all, err := service.store.ListRequirements(ctx)
	if err != nil {
		return err
	}
	for _, other := range all {
		for _, dependency := range other.DependsOn {
			if strings.TrimSpace(dependency) == requirement.ID {
				return fmt.Errorf("%w: 需求仍被「%s」引用，请先调整依赖或归档", ErrConflict, other.Title)
			}
		}
	}
	if err := service.store.DeleteRequirement(ctx, requirement.ID, expectedUpdatedAt); err != nil {
		return err
	}
	service.clearLoopMessage(requirement.ID)
	service.Notify()
	return nil
}

// Reorder 按显式 ID 顺序重排需求。
func (service *Service) Reorder(ctx context.Context, ids []string) error {
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	items, err := service.store.ListRequirements(ctx)
	if err != nil {
		return err
	}
	positions := make(map[string]int, len(ids))
	for index, id := range ids {
		positions[strings.TrimSpace(id)] = index + 1
	}
	now := service.Now()
	for _, item := range items {
		position, found := positions[item.ID]
		if !found || item.Position == position {
			continue
		}
		item.Position = position
		item.UpdatedAt = max(now, item.UpdatedAt+1)
		if err := service.store.SaveRequirement(ctx, item); err != nil {
			return err
		}
	}
	service.Notify()
	return nil
}

// Refine 手动触发 AI 需求优化；必须指定 Work 工作区路径。
func (service *Service) Refine(ctx context.Context, id, workspacePath, workspaceLabel, workspaceKind string, expectedUpdatedAt int64) (Requirement, error) {
	requirement, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if expectedUpdatedAt <= 0 || requirement.UpdatedAt != expectedUpdatedAt {
		return Requirement{}, ErrEditConflict
	}
	if requirement.Workflow != nil {
		return Requirement{}, fmt.Errorf("%w: 已启用独立规划阶段", ErrConflict)
	}
	if requirement.SessionID != "" || (requirement.Status != StatusIdea && requirement.Status != StatusReady) {
		return Requirement{}, fmt.Errorf("%w: 需求已执行或已被修改，请通过纠偏调整", ErrConflict)
	}
	workspacePath, err = NormalizeWorkspacePath(workspacePath)
	if err != nil {
		return Requirement{}, err
	}
	if workspacePath == "" {
		workspacePath = requirement.WorkspacePath
	}
	if workspacePath == "" {
		return Requirement{}, fmt.Errorf("%w: 优化需求前必须指定 Work 工作区", ErrInvalid)
	}
	requirement.WorkspacePath = workspacePath
	if label := strings.TrimSpace(workspaceLabel); label != "" {
		requirement.WorkspaceLabel = label
	}
	if kind := strings.TrimSpace(workspaceKind); kind != "" {
		requirement.WorkspaceKind = kind
	}
	settings, err := service.store.GetSchedulerSettings(ctx)
	if err != nil {
		return Requirement{}, err
	}
	settings = settings.Normalized()
	if strings.TrimSpace(settings.Provider) == "" || strings.TrimSpace(settings.Model) == "" {
		return Requirement{}, fmt.Errorf("%w: 调度器未配置 Provider/Model，无法优化需求", ErrInvalid)
	}
	if service.model == nil {
		return Requirement{}, fmt.Errorf("%w: 模型客户端未配置", ErrInvalid)
	}
	output, err := service.model.Complete(ctx, ModelRequest{
		Provider:   settings.Provider,
		Model:      settings.Model,
		AccountRef: settings.AccountRef,
		System:     RefineSystemPrompt,
		Prompt:     BuildRefinePrompt(requirement),
	})
	if err != nil {
		return Requirement{}, err
	}
	title, summary, steps, acceptance := ParseRefinement(output, requirement.Title)
	if len(steps) == 0 {
		return Requirement{}, fmt.Errorf("%w: 模型没有返回可执行步骤", ErrInvalid)
	}
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if current.UpdatedAt != expectedUpdatedAt {
		return Requirement{}, ErrEditConflict
	}
	if current.SessionID != "" || (current.Status != StatusIdea && current.Status != StatusReady) || current.ExecutionRevision != requirement.ExecutionRevision {
		return Requirement{}, fmt.Errorf("%w: 需求已执行或已被修改，请通过纠偏调整", ErrConflict)
	}
	if err := service.checkWorktreePath(ctx, current.WorkspacePath, requirement.WorkspacePath); err != nil {
		return Requirement{}, err
	}
	current.WorkspacePath = requirement.WorkspacePath
	current.WorkspaceLabel = requirement.WorkspaceLabel
	current.WorkspaceKind = requirement.WorkspaceKind
	current.Title = title
	current.Description = composeRefinedDescription(current.Description, summary, steps, acceptance)
	current.Steps = normalizeSteps(steps)
	current.CurrentStepIndex = -1
	current.NextAction = current.Steps[0].Text
	current.RefinedAt = service.Now()
	current.UpdatedAt = max(current.RefinedAt, current.UpdatedAt+1)
	event := service.cardEvent(current, "refined", fmt.Sprintf("AI 拆解为 %d 个步骤", len(steps)), current.UpdatedAt)
	if err := service.store.SaveRequirementEdit(ctx, current, expectedUpdatedAt, event); err != nil {
		return Requirement{}, err
	}
	service.Notify()
	return current, nil
}

// Dispatch 手动或调度器触发一次执行。

// ResetToReady 把卡住的执行态重新放回待排期；只作用于 active 状态。
func (service *Service) ResetToReady(ctx context.Context, id string, note string) (Requirement, error) {
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	requirement, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	if requirement.Workflow != nil || !requirement.IsActive() || requirement.Status == StatusPaused {
		return requirement, nil
	}
	requirement.Status = StatusReady
	requirement.Progress = executionProgress(requirement.Steps)
	requirement.ProgressNote = strings.TrimSpace(note)
	if requirement.ProgressNote == "" {
		requirement.ProgressNote = "重新排期"
	}
	requirement.SessionID = ""
	requirement.TurnID = ""
	requirement.LastError = ""
	requirement.UpdatedAt = service.Now()
	service.clearLoopMessage(requirement.ID)
	if err := service.store.SaveRequirement(ctx, requirement); err != nil {
		return Requirement{}, err
	}
	service.appendEvent(ctx, requirement.ID, "requeued", requirement.ProgressNote)
	service.Notify()
	return requirement, nil
}

// Cancel 中断需求对应的执行会话。

// Pause 暂停正在执行的需求，保留原会话、工作区和实际账号上下文。

// Resume 在原会话上继续需求，不新建会话，也不丢失账号、模型、effort 与工作区。

// ContinueLoop 在 loop 模式一轮结束后做自动验收：完成标记 → 直接停止；
// 无标记 → AI 验收员判断；连续两轮回复完全相同 → 自动停止等待人工确认。
// 不再用固定 5 轮强行截断。

// beginLoopReview 只在短写锁内推进状态，模型验收在释放锁后执行。

// updateLoopReview 丢弃已经过期的验收结果，避免覆盖提交或另一轮执行。

// stopLoopStalled 在连续两轮回复完全相同时停止，避免模型空转。

func (service *Service) clearLoopMessage(id string) {
	service.loopMu.Lock()
	defer service.loopMu.Unlock()
	delete(service.lastLoopMessage, id)
}

// SetSubmitter 注入工作区提交适配器；服务本身不依赖 Git 或远程 SSH。
func (service *Service) SetSubmitter(submitter Submitter) { service.submitter = submitter }

// SetEmbeddedEffortResolver injects model-catalog embedded effort lookup so
// custom scheduler orchestration validates with the same rule as Codex Agents.
func (service *Service) SetEmbeddedEffortResolver(resolver func(context.Context) map[string]string) {
	service.embeddedEfforts = resolver
}

// Submit 在 Review 通过后创建隔离的工作区提交凭证，并把需求推进到 done。
// 重复提交是幂等的：已提交需求直接返回已有记录。

// MarkDone 保留兼容入口；新流程应调用 Submit。
func (service *Service) MarkDone(ctx context.Context, id string) (Requirement, error) {
	return service.Submit(ctx, id, "")
}

// Settings 返回调度器设置。
func (service *Service) Settings(ctx context.Context) (SchedulerSettings, error) {
	settings, err := service.store.GetSchedulerSettings(ctx)
	if err != nil {
		return SchedulerSettings{}, err
	}
	return settings.Normalized(), nil
}

// UpdateSettings 更新调度器设置。
func (service *Service) UpdateSettings(ctx context.Context, settings SchedulerSettings) (SchedulerSettings, error) {
	// Serialize the enabled flag with the last capacity check and claim.
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetSchedulerSettings(ctx)
	if err != nil {
		return SchedulerSettings{}, err
	}
	if settings.UpdatedAt < 0 || settings.UpdatedAt != current.UpdatedAt {
		return SchedulerSettings{}, ErrSchedulerConflict
	}
	if settings.MaxParallel < 1 || settings.MaxParallel > parallelCeiling || settings.DynamicParallel && settings.MaxParallel < dynamicFloor {
		return SchedulerSettings{}, fmt.Errorf("%w: 固定并行数须为 1–10，动态上限须为 4–10", ErrInvalid)
	}
	if settings.Orchestration != nil {
		var embedded map[string]string
		if service.embeddedEfforts != nil {
			embedded = service.embeddedEfforts(ctx)
		}
		if err := settings.Orchestration.Validate(embedded); err != nil {
			return SchedulerSettings{}, err
		}
	}
	settings = settings.Normalized()
	settings.UpdatedAt = max(service.Now(), current.UpdatedAt+1)
	if err := service.store.SaveSchedulerSettings(ctx, settings, current.UpdatedAt); err != nil {
		return SchedulerSettings{}, err
	}
	service.budget.Store(&parallelBudget{version: settings.UpdatedAt, limit: dynamicFloor})
	service.Notify()
	return settings, nil
}

// Events 返回需求时间线。
func (service *Service) Events(ctx context.Context, id string) ([]Event, error) {
	events, err := service.store.ListEvents(ctx, id, 100)
	for i := range events {
		events[i].displayFailure()
	}
	return events, err
}

// Subscribe 返回需求变更通知；调用方必须执行 cancel。
func (service *Service) Subscribe() (<-chan struct{}, func()) {
	service.subscribersMu.Lock()
	defer service.subscribersMu.Unlock()
	if service.subscribers == nil {
		service.subscribers = map[int]chan struct{}{}
	}
	id := service.nextSubID
	service.nextSubID++
	channel := make(chan struct{}, 1)
	service.subscribers[id] = channel
	return channel, func() {
		service.subscribersMu.Lock()
		defer service.subscribersMu.Unlock()
		if existing, ok := service.subscribers[id]; ok {
			delete(service.subscribers, id)
			close(existing)
		}
	}
}

// Notify 通知所有订阅者；慢消费者不会阻塞写路径。
func (service *Service) Notify() {
	service.subscribersMu.Lock()
	defer service.subscribersMu.Unlock()
	for _, channel := range service.subscribers {
		select {
		case channel <- struct{}{}:
		default:
		}
	}
}

func (service *Service) appendEvent(ctx context.Context, requirementID, kind, message string) {
	item, err := service.store.GetRequirement(ctx, requirementID)
	if err != nil {
		item = Requirement{ID: requirementID, CurrentStepIndex: -1}
	}
	_ = service.store.AppendEvent(ctx, service.cardEvent(item, kind, message, service.Now()))
}

func (service *Service) cardEvent(item Requirement, kind, message string, at int64) Event {
	event := Event{ID: service.newID("evt"), RequirementID: item.ID, Kind: kind, Message: message,
		At: at, StepIndex: item.CurrentStepIndex, Actor: "system", Progress: item.Progress, Revision: item.ExecutionRevision}
	if event.StepIndex >= 0 && event.StepIndex < len(item.Steps) {
		event.StepStatus = item.Steps[event.StepIndex].Status
	}
	return event
}

func normalizeSteps(steps []Step) []Step {
	out := make([]Step, 0, len(steps))
	for _, step := range steps {
		text := strings.TrimSpace(step.Text)
		if text == "" {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(step.Status))
		switch status {
		case "done", "running", "pending", "blocked":
		default:
			status = "pending"
		}
		step.Text = text
		step.Status = status
		step.Index = len(out)
		if strings.TrimSpace(step.ID) == "" {
			step.ID = fmt.Sprintf("step_%d", len(out)+1)
		}
		out = append(out, step)
	}
	return out
}

func clampProgress(value int) int {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func strPtr(value string) *string { return &value }

// GoalObjective 返回写入会话 goal 的目标文本。
func (requirement Requirement) GoalObjective() string {
	description := strings.TrimSpace(requirement.Description)
	if description == "" {
		return requirement.Title
	}
	return requirement.Title + "\n\n" + description
}

// BuildWorkPrompt 把需求卡片展开成执行 Agent 的任务说明。

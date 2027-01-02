package requirements

import "context"

// Store 是需求的持久化端口。
type Store interface {
	ListRequirements(ctx context.Context) ([]Requirement, error)
	GetRequirement(ctx context.Context, id string) (Requirement, error)
	SaveRequirement(ctx context.Context, requirement Requirement) error
	SaveRequirementWithEvent(ctx context.Context, requirement Requirement, event Event) error
	// SaveRequirementEdit compares the version and commits the card and ordered events together. Never inserts a missing card.
	SaveRequirementEdit(ctx context.Context, requirement Requirement, expectedUpdatedAt int64, event Event, additional ...Event) error
	// AttachWorkSession 把执行会话身份和实际分配写回卡片；不改写已被事件推进的状态。
	AttachWorkSession(ctx context.Context, id, sessionID string, assignment WorkAssignment, at int64) (Requirement, error)
	DeleteRequirement(ctx context.Context, id string, expectedUpdatedAt int64) error

	AppendEvent(ctx context.Context, event Event) error
	ListEvents(ctx context.Context, requirementID string, limit int) ([]Event, error)

	GetSchedulerSettings(ctx context.Context) (SchedulerSettings, error)
	SaveSchedulerSettings(ctx context.Context, settings SchedulerSettings, expectedUpdatedAt int64) error
}

// ModelRequest 是需求优化的一次模型调用。
type ModelRequest struct {
	Provider   string
	Model      string
	AccountRef string
	System     string
	Prompt     string
}

// ModelClient 返回模型原始文本输出。
type ModelClient interface {
	Complete(ctx context.Context, request ModelRequest) (string, error)
}

// WorkAssignment 是一次调度实际选中的执行目标。
type WorkAssignment struct {
	Provider        string
	Harness         string
	Execution       string
	ServerProfileID string
	ServerLabel     string
	AccountRef      string
	Model           string
	Effort          string
	ServiceTier     string
}

// WorkRequest 描述一次执行会话的创建参数。
type WorkRequest struct {
	RequirementID   string
	Title           string
	Prompt          string
	Mode            string
	WorkspacePath   string
	WorkspaceLabel  string
	WorkspaceKind   string
	ServerProfileID string
	Provider        string
	Model           string
	AccountRef      string
	Effort          string
	GoalObjective   string
	Steps           []Step
	ServiceTier     string
	Orchestration   *SchedulerOrchestration
}

// WorkHandle 是执行器创建会话后的身份与最终分配。
type WorkHandle struct {
	SessionID  string
	Assignment WorkAssignment
}

// Submission 是一次 Review 通过后的工作区提交凭证。提交使用隔离的 Git
// 检查点，不会直接改写当前分支；Commit 是可审计、可回滚的提交对象哈希。
type Submission struct {
	Commit  string
	Mode    string
	Message string
}

// Submitter 负责把已通过 Review 的工作区变成可审计的提交凭证。
type Submitter interface {
	Submit(ctx context.Context, requirement Requirement, message string) (Submission, error)
}

// Dispatcher 负责把需求变成真实的 AI 工作会话并派发执行任务。
type Dispatcher interface {
	Start(ctx context.Context, request WorkRequest) (WorkHandle, error)
	Interrupt(ctx context.Context, sessionID string) error
}

// ResumeRequest 描述在同一执行会话上继续需求所需的最小上下文。
type ResumeRequest struct {
	RequirementID   string
	SessionID       string
	Prompt          string
	Model           string
	Effort          string
	Steps           []Step
	ServerProfileID string
	WorkspaceKind   string
	PreviousTurnID  string
	ServiceTier     string
}

// PausableDispatcher 是可选的执行器暂停/继续能力。保留为扩展接口，避免
// 影响只实现基础 Dispatcher 的测试替身与第三方执行器。
type PausableDispatcher interface {
	Pause(ctx context.Context, sessionID string) error
	Resume(ctx context.Context, request ResumeRequest) error
}

// Scheduler 是调度循环的最小生命周期。
type Scheduler interface {
	Start(ctx context.Context)
	Stop()
	RunOnce(ctx context.Context) (DispatchSummary, error)
	Status() SchedulerStatus
}

// DispatchSummary 是一次调度扫描的结果。
type DispatchSummary struct {
	Scanned   int    `json:"scanned"`
	Started   int    `json:"started"`
	Skipped   int    `json:"skipped"`
	Failed    int    `json:"failed"`
	LastRun   int64  `json:"lastRun"`
	LastError string `json:"lastError"`
}

// SchedulerStatus 是调度器对外状态。
type SchedulerStatus struct {
	Enabled                   bool              `json:"enabled"`
	ServerProfileID           string            `json:"serverProfileId"`
	ServerLabel               string            `json:"serverLabel"`
	Provider                  string            `json:"provider"`
	Model                     string            `json:"model"`
	AccountRef                string            `json:"accountRef"`
	ReasoningEffort           string            `json:"reasoningEffort"`
	ServiceTier               string            `json:"serviceTier,omitempty"`
	DynamicParallel           bool              `json:"dynamicParallel"`
	EffectiveParallel         int               `json:"effectiveParallel"`
	MaxParallel               int               `json:"maxParallel"`
	Running                   int               `json:"running"`
	Unconfirmed               int               `json:"unconfirmed"`
	Unavailable               bool              `json:"unavailable,omitempty"`
	Queued                    int               `json:"queued"`
	Ready                     int               `json:"ready"`
	PendingAcceptance         int               `json:"pendingAcceptance,omitempty"`
	PendingPublication        int               `json:"pendingPublication,omitempty"`
	PendingRework             int               `json:"pendingRework,omitempty"`
	WorkspaceBlocked          int               `json:"workspaceBlocked,omitempty"`
	OrchestrationMode         string            `json:"orchestrationMode,omitempty"`
	OrchestrationDriveMode    string            `json:"orchestrationDriveMode,omitempty"`
	OrchestrationEnabledRoles []string          `json:"orchestrationEnabledRoles,omitempty"`
	OrchestrationRoleModels   map[string]string `json:"orchestrationRoleModels,omitempty"`
	LastRun                   int64             `json:"lastRun"`
	LastError                 string            `json:"lastError"`
}

// Package requirements 是「需求管理」的领域层：工作区绑定、需求状态机、
// AI 拆解与调度编排都集中在这里，HTTP/存储/模型/执行只是端口。
package requirements

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 需求状态。
//
//	idea     临时想法，未确认，不可调度
//	ready    已确认，等待调度器排期
//	queued   调度器已领取，正在创建执行会话
//	running  AI 正在执行
//	waiting  执行中等待用户输入或审批
//	paused   用户主动暂停，保留原会话以便继续
//	completed 执行已完成，等待进入 Review
//	review   已进入 Review，等待提交
//	done     已提交并关闭
//	blocked  执行失败或缺少必要条件
//	archived 归档，不参与调度
const (
	StatusIdea      = "idea"
	StatusReady     = "ready"
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusWaiting   = "waiting"
	StatusPaused    = "paused"
	StatusCompleted = "completed"
	StatusReview    = "review"
	StatusDone      = "done"
	StatusBlocked   = "blocked"
	StatusArchived  = "archived"
)

// 执行模式：plan 先计划再执行；goal 以目标为标准推进；loop 每轮检查目标并续跑。
const (
	ModePlan = "plan"
	ModeGoal = "goal"
	ModeLoop = "loop"
)

// 优先级按数值升序执行。
const (
	PriorityHigh   = 0
	PriorityNormal = 1
	PriorityLow    = 2
)

var (
	// ErrNotFound 表示需求或工作区不存在。
	ErrNotFound = errors.New("requirements_not_found")
	// ErrInvalid 表示输入不满足领域约束。
	ErrInvalid = errors.New("requirements_invalid")
	// ErrConflict 表示状态迁移或并发写入不被允许。
	ErrConflict = errors.New("requirements_conflict")
	// ErrEditConflict 只用于打开后已变更或缺少版本的卡片，不等同于状态机拒绝。
	ErrEditConflict = fmt.Errorf("%w: 需求版本缺失或已变化，请重新打开核对后再操作", ErrConflict)
	// ErrSchedulerConflict identifies an out-of-date scheduler form, not a card edit.
	ErrSchedulerConflict = fmt.Errorf("%w: 调度配置版本缺失或已变化，请刷新并核对执行账号", ErrConflict)
	// ErrUnavailable 表示执行依赖（账号、会话运行时）暂时不可用。
	ErrUnavailable = errors.New("requirements_unavailable")
)

// Step 是需求拆解后的一个可执行步骤。除了状态，还记录执行上下文，
// 让用户能看见“现在做到哪一步、何时开始、产出了什么、为什么阻塞”。
type Step struct {
	ID            string `json:"id,omitempty"`
	Index         int    `json:"index"`
	Text          string `json:"text"`
	Status        string `json:"status"`
	StartedAt     int64  `json:"startedAt,omitempty"`
	CompletedAt   int64  `json:"completedAt,omitempty"`
	InputSummary  string `json:"inputSummary,omitempty"`
	OutputSummary string `json:"outputSummary,omitempty"`
	BlockedReason string `json:"blockedReason,omitempty"`
	// Projection ownership only. Completion is verified from the event chain.
	ReportStageRunID string `json:"reportStageRunId,omitempty"`
}

// Intervention 是用户在暂停、等待输入或 Review 阶段补充的指导/纠偏记录。
// 它是需求上下文的一部分，会随原会话继续或新 revision 执行，并保留审计链。
type Intervention struct {
	Worktree *StageWorktree `json:"worktree,omitempty"`

	RequestID       string `json:"requestId,omitempty"`
	ID              string `json:"id"`
	Type            string `json:"type"`
	Message         string `json:"message"`
	TargetStepIndex int    `json:"targetStepIndex"`
	Status          string `json:"status"`
	PreviousSteps   []Step `json:"previousSteps,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
	AppliedAt       int64  `json:"appliedAt,omitempty"`
	FromRevision    int    `json:"fromRevision"`
	ToRevision      int    `json:"toRevision"`
	Author          string `json:"author,omitempty"`
}

// WorkspaceKind 是 Work 工作区的来源类型，与 /ui/chat（Work）完全同源。
const (
	WorkspaceKindLocal     = "local"
	WorkspaceKindSSH       = "ssh"
	WorkspaceKindConnector = "connector"
)

// 执行方式：原生账号 / Relay 固定账号 / 网关池化。
const (
	ExecutionNative  = "native"
	ExecutionRelay   = "relay"
	ExecutionGateway = "gateway"
)

// SupportsIndependentEffort 表示该 Provider 的会话策略确实会消费独立 effort。
// 目前 Codex 的原生驱动读 policy.reasoningEffort；AGY 则由模型变体决定。
func SupportsIndependentEffort(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), "codex")
}

// DeriveEffortFromModel 从模型 ID 的 -low/-medium/-high/-xhigh 后缀推导思考强度。
// 这是 AGY 模型目录的真实表达方式：选中变体就是选择强度。
func DeriveEffortFromModel(model string) string {
	normalized := strings.ToLower(strings.TrimSpace(model))
	for _, effort := range []string{"xhigh", "medium", "high", "low"} {
		if strings.HasSuffix(normalized, "-"+effort) {
			return effort
		}
	}
	return ""
}

// NormalizeWorkspacePath 校验 Work 工作区路径。
// 本地项目就是项目绝对路径；SSH 工作区是 Server 生成的影子路径。
// 需求不再拥有额外的“工作区实体”，只引用 Work 里已经存在的路径。
func NormalizeWorkspacePath(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: 工作区必须是绝对路径：%s", ErrInvalid, path)
	}
	return filepath.Clean(path), nil
}

// ReviewFileChange 是冻结的审核候选快照中的一项文件变更。
type ReviewFileChange struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

// ReviewSnapshot 是独立审核前固定的候选快照；批准和提交必须引用同一 SHA。
// Files 只用于展示，TotalFiles 和 FilesTruncated 标明列表是否完整。
type ReviewSnapshot struct {
	CommitSHA      string             `json:"commitSha"`
	TreeSHA        string             `json:"treeSha"`
	BaseSHA        string             `json:"baseSha"`
	Message        string             `json:"message"`
	Mode           string             `json:"mode"`
	Revision       int                `json:"revision"`
	CreatedAt      int64              `json:"createdAt"`
	Files          []ReviewFileChange `json:"files"`
	TotalFiles     int                `json:"totalFiles"`
	FilesTruncated bool               `json:"filesTruncated,omitempty"`
}

// SourcePublication 是已审候选发布到不可变本地源码分支后的回执。
// 它不表示已合并主分支、推送远程或部署。
type SourcePublication struct {
	SourceRef    string `json:"sourceRef"`
	SourceCommit string `json:"sourceCommit"`
	SourceTree   string `json:"sourceTree"`
	CandidateSHA string `json:"candidateSha"`
	Revision     int    `json:"revision"`
	OperationID  string `json:"operationId"`
	ReceiptRef   string `json:"receiptRef"`
	PublishedAt  int64  `json:"publishedAt"`
}

// Requirement 是需求卡片。
type Requirement struct {
	Workflow          *WorkflowConfig `json:"workflow,omitempty"`
	ActiveStageRunID  string          `json:"activeStageRunId,omitempty"`
	ActiveStage       string          `json:"activeStage,omitempty"`
	ActiveStageStatus string          `json:"activeStageStatus,omitempty"`
	// Read-only projections; never accept a verdict or a lock from a client.
	ReviewVerdict      string     `json:"reviewVerdict,omitempty"`
	WorkspaceBlockedBy string     `json:"workspaceBlockedBy,omitempty"`
	StageAccountIssue  string     `json:"stageAccountIssue,omitempty"`
	StageRuns          []StageRun `json:"-"`
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	Description        string     `json:"description"`
	Status             string     `json:"status"`
	Priority           int        `json:"priority"`
	Position           int        `json:"position"`
	// WorkspacePath 直接引用 /ui/chat（Work）里的项目/远程工作区路径。
	WorkspacePath  string `json:"workspacePath"`
	WorkspaceLabel string `json:"workspaceLabel"`
	WorkspaceKind  string `json:"workspaceKind"`
	// 调度安排：记录实际执行的 provider/harness、原生账号或 relay、模型与思考强度。
	AssignedProvider        string             `json:"assignedProvider"`
	AssignedHarness         string             `json:"assignedHarness"`
	AssignedExecution       string             `json:"assignedExecution"`
	AssignedServerProfileID string             `json:"assignedServerProfileId"`
	AssignedServerLabel     string             `json:"assignedServerLabel"`
	AssignedAccountRef      string             `json:"assignedAccountRef"`
	AssignedModel           string             `json:"assignedModel"`
	AssignedEffort          string             `json:"assignedEffort"`
	AssignedServiceTier     string             `json:"assignedServiceTier,omitempty"`
	AssignedAt              int64              `json:"assignedAt"`
	Mode                    string             `json:"mode"`
	Parallel                bool               `json:"parallel"`
	Steps                   []Step             `json:"steps"`
	CurrentStepIndex        int                `json:"currentStepIndex"`
	CurrentAction           string             `json:"currentAction"`
	NextAction              string             `json:"nextAction"`
	ExecutionRevision       int                `json:"executionRevision"`
	Interventions           []Intervention     `json:"interventions,omitempty"`
	DependsOn               []string           `json:"dependsOn,omitempty"`
	RequirePublishedDeps    bool               `json:"requirePublishedDependencies,omitempty"`
	PendingSourceLoop       string             `json:"-"`
	RefinedAt               int64              `json:"refinedAt"`
	Progress                int                `json:"progress"`
	ProgressNote            string             `json:"progressNote"`
	SessionID               string             `json:"sessionId"`
	TurnID                  string             `json:"turnId"`
	LoopCount               int                `json:"loopCount"`
	LastError               string             `json:"lastError"`
	Source                  string             `json:"source"`
	CreatedAt               int64              `json:"createdAt"`
	UpdatedAt               int64              `json:"updatedAt"`
	StartedAt               int64              `json:"startedAt"`
	CompletedAt             int64              `json:"completedAt"`
	ReviewSnapshot          *ReviewSnapshot    `json:"reviewSnapshot,omitempty"`
	Publication             *SourcePublication `json:"publication,omitempty"`
	ReviewedCommitSHA       string             `json:"reviewedCommitSha,omitempty"`
	ReviewedCommitMode      string             `json:"reviewedCommitMode,omitempty"`
	ReviewSummary           string             `json:"reviewSummary,omitempty"`
	ReviewedAt              int64              `json:"reviewedAt,omitempty"`
	ReviewedRevision        int                `json:"reviewedRevision,omitempty"`
	CommitSHA               string             `json:"commitSha"`
	CommitMessage           string             `json:"commitMessage"`
	CommitMode              string             `json:"commitMode"`
	CommitError             string             `json:"commitError"`
	SubmittedAt             int64              `json:"submittedAt"`
}

// SchedulerSettings 是调度器的 AI 执行目标配置。
type SchedulerSettings struct {
	Enabled         bool                    `json:"enabled"`
	ServerProfileID string                  `json:"serverProfileId"`
	ServerLabel     string                  `json:"serverLabel"`
	Provider        string                  `json:"provider"`
	Model           string                  `json:"model"`
	AccountRef      string                  `json:"accountRef"`
	ReasoningEffort string                  `json:"reasoningEffort"`
	ServiceTier     string                  `json:"serviceTier,omitempty"`
	DynamicParallel bool                    `json:"dynamicParallel"`
	MaxParallel     int                     `json:"maxParallel"`
	Orchestration   *SchedulerOrchestration `json:"orchestration,omitempty"`
	UpdatedAt       int64                   `json:"updatedAt"`
}

// DefaultSchedulerSettings 只给启用与并行度，不再硬编码 Provider/Model。
// 执行目标必须来自当前机器实际存在的账号与模型目录，而不是某个部署的默认值。
func DefaultSchedulerSettings() SchedulerSettings {
	return SchedulerSettings{Enabled: true, MaxParallel: 2}
}

// Normalized 清理调度器配置。
func (settings SchedulerSettings) Normalized() SchedulerSettings {
	settings.ServerProfileID = strings.TrimSpace(settings.ServerProfileID)
	settings.ServerLabel = strings.TrimSpace(settings.ServerLabel)
	if settings.ServerProfileID == "" {
		settings.ServerLabel = ""
	}
	settings.Provider = strings.TrimSpace(settings.Provider)
	settings.Model = strings.TrimSpace(settings.Model)
	settings.AccountRef = strings.TrimSpace(settings.AccountRef)
	settings.ReasoningEffort = strings.ToLower(strings.TrimSpace(settings.ReasoningEffort))
	settings.ServiceTier = strings.ToLower(strings.TrimSpace(settings.ServiceTier))
	if settings.Provider != "codex" {
		settings.ServiceTier = ""
	}
	if settings.ServiceTier != "" && settings.ServiceTier != "fast" && settings.ServiceTier != "priority" && settings.ServiceTier != "default" {
		settings.ServiceTier = ""
	}
	if derived := DeriveEffortFromModel(settings.Model); derived != "" {
		// AGY 等 Provider 把思考强度编码在模型 ID 里；记录必须与真实模型一致。
		settings.ReasoningEffort = derived
	} else if settings.Provider == "agy" || !SupportsIndependentEffort(settings.Provider) {
		// 没有独立 effort 通道的 Provider 不要伪装成 xhigh。
		settings.ReasoningEffort = ""
	} else if settings.ReasoningEffort == "" {
		settings.ReasoningEffort = "xhigh"
	}
	if settings.MaxParallel <= 0 {
		settings.MaxParallel = 2
	}
	if settings.DynamicParallel {
		settings.MaxParallel = max(dynamicFloor, settings.MaxParallel)
	}
	settings.MaxParallel = min(parallelCeiling, settings.MaxParallel)
	if settings.Orchestration != nil {
		settings.Orchestration = settings.Orchestration.Normalized()
	}
	return settings
}

// Event 是需求时间线事件。
type Event struct {
	StageRunID    string `json:"stageRunId,omitempty"`
	TurnID        string `json:"turnId,omitempty"`
	ID            string `json:"id"`
	RequirementID string `json:"requirementId"`
	Kind          string `json:"kind"`
	Message       string `json:"message"`
	At            int64  `json:"at"`
	StepIndex     int    `json:"stepIndex"`
	StepStatus    string `json:"stepStatus,omitempty"`
	Progress      int    `json:"progress,omitempty"`
	Revision      int    `json:"revision,omitempty"`
	Actor         string `json:"actor,omitempty"`
	ActorSource   string `json:"actorSource,omitempty"`
	ReviewRunID   string `json:"reviewRunId,omitempty"`
}

// RequirementPatch 是局部更新；nil 表示不修改。
type RequirementPatch struct {
	// ExecutionRevision does not advance when an operator edits a draft.
	ExpectedUpdatedAt    int64 `json:"expectedUpdatedAt"`
	RequirePublishedDeps *bool `json:"requirePublishedDependencies,omitempty"`

	Workflow       json.RawMessage `json:"workflow,omitempty"`
	Title          *string         `json:"title,omitempty"`
	Description    *string         `json:"description,omitempty"`
	Status         *string         `json:"status,omitempty"`
	Priority       *int            `json:"priority,omitempty"`
	Position       *int            `json:"position,omitempty"`
	WorkspacePath  *string         `json:"workspacePath,omitempty"`
	WorkspaceLabel *string         `json:"workspaceLabel,omitempty"`
	WorkspaceKind  *string         `json:"workspaceKind,omitempty"`
	Mode           *string         `json:"mode,omitempty"`
	Parallel       *bool           `json:"parallel,omitempty"`
	Steps          *[]Step         `json:"steps,omitempty"`
	DependsOn      *[]string       `json:"dependsOn,omitempty"`
}

// ProgressUpdate 是执行器回写的进度。
type ProgressUpdate struct {
	StageEventSeq int64
	StageRunID    string
	Kind          string
	Actor         string
	Status        string
	Progress      int
	Note          string
	TurnID        string
	SessionID     string
	LastError     string
	StepIndex     int
	StepStatus    string
	CurrentAction string
	NextAction    string
	InputSummary  string
	OutputSummary string
	BlockedReason string
}

// InterventionInput 是用户补充说明或纠偏请求。
type InterventionInput struct {
	RequestID       string `json:"requestId,omitempty"`
	Type            string `json:"type"`
	Message         string `json:"message"`
	TargetStepIndex int    `json:"targetStepIndex"`
	Author          string `json:"author"`
}

// NormalizeStatus 校验并返回规范状态。
func NormalizeStatus(raw string) (string, error) {
	status := strings.ToLower(strings.TrimSpace(raw))
	switch status {
	case StatusIdea, StatusReady, StatusQueued, StatusRunning, StatusWaiting, StatusPaused, StatusCompleted, StatusReview, StatusDone, StatusBlocked, StatusArchived:
		return status, nil
	default:
		return "", fmt.Errorf("%w: 未知需求状态 %q", ErrInvalid, raw)
	}
}

// NormalizeMode 校验执行模式。
func NormalizeMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return ModePlan, nil
	}
	switch mode {
	case ModePlan, ModeGoal, ModeLoop:
		return mode, nil
	default:
		return "", fmt.Errorf("%w: 未知执行模式 %q", ErrInvalid, raw)
	}
}

// NormalizePriority 把输入限制在已知优先级。
func NormalizePriority(value int) int {
	if value < PriorityHigh {
		return PriorityHigh
	}
	if value > PriorityLow {
		return PriorityLow
	}
	return value
}

// CanDispatch 只有已确认且已绑定工作区的需求可以进入调度。
func (requirement Requirement) CanDispatch() bool {
	if requirement.WorkspacePath == "" {
		return false
	}
	switch requirement.Status {
	case StatusReady:
		return true
	default:
		return false
	}
}

// IsActive 表示该需求正在占用执行槽位。
func (requirement Requirement) IsActive() bool {
	switch requirement.Status {
	case StatusQueued, StatusRunning, StatusWaiting, StatusPaused:
		return true
	default:
		return false
	}
}

// StepsDone 返回已完成步骤数。
func StepsDone(steps []Step) int {
	done := 0
	for _, step := range steps {
		if step.Status == "done" {
			done++
		}
	}
	return done
}

// SortRequirements 按优先级、人工顺序与创建时间排序。
func SortRequirements(items []Requirement) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		if items[i].Position != items[j].Position {
			return items[i].Position < items[j].Position
		}
		return items[i].CreatedAt < items[j].CreatedAt
	})
}

// Transition 校验需求状态迁移；调度器只能驱动与执行相关的状态。
func Transition(current, next string) error {
	if current == next {
		return nil
	}
	allowed := map[string]map[string]struct{}{
		StatusIdea:      {StatusReady: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusReady:     {StatusIdea: {}, StatusQueued: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusQueued:    {StatusRunning: {}, StatusReady: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusRunning:   {StatusWaiting: {}, StatusPaused: {}, StatusCompleted: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusWaiting:   {StatusRunning: {}, StatusPaused: {}, StatusCompleted: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusPaused:    {StatusRunning: {}, StatusReady: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusCompleted: {StatusReview: {}, StatusReady: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusReview:    {StatusDone: {}, StatusRunning: {}, StatusReady: {}, StatusBlocked: {}, StatusArchived: {}},
		StatusBlocked:   {StatusReady: {}, StatusArchived: {}},
		StatusDone:      {StatusReady: {}, StatusArchived: {}},
		StatusArchived:  {StatusReady: {}},
	}
	if _, ok := allowed[current][next]; !ok {
		return fmt.Errorf("%w: 不允许从 %s 迁移到 %s", ErrConflict, current, next)
	}
	return nil
}

// NowMillis 返回毫秒时间戳；测试与回放共用。
func NowMillis(clock func() time.Time) int64 {
	if clock == nil {
		return time.Now().UnixMilli()
	}
	return clock().UnixMilli()
}

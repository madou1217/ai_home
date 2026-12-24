// Package codexagents 管理 Codex 多 Agent 调度配置（AIH Server 网关驱动与 OAuth 直连驱动）、
// 账号级覆盖优先级、硬性约束校验以及原生 Codex TOML / CLI 参数物化。
package codexagents

import (
	"fmt"
	"slices"
	"strings"
)

// DriveMode 决定 Codex 请求经由 AIH Server 网关还是直连 ChatGPT OAuth。
type DriveMode string

const (
	DriveModeAIHServer DriveMode = "aih_server"
	DriveModeOAuth     DriveMode = "oauth"
)

// ParseDriveMode 解析并校验驱动模式。
func ParseDriveMode(raw string) (DriveMode, error) {
	switch DriveMode(strings.ToLower(strings.TrimSpace(raw))) {
	case DriveModeAIHServer:
		return DriveModeAIHServer, nil
	case DriveModeOAuth:
		return DriveModeOAuth, nil
	default:
		return "", fmt.Errorf("未知的驱动模式 %q（仅支持 aih_server / oauth）", raw)
	}
}

// RoleID 标识 8 个标准 Codex Agent 角色。
type RoleID string

const (
	RoleOrchestrator RoleID = "orchestrator"
	RolePlanner      RoleID = "planner"
	RoleBackend      RoleID = "backend"
	RoleExecutor     RoleID = "executor"
	RoleFrontend     RoleID = "frontend"
	RoleReviewer     RoleID = "reviewer"
	RoleTester       RoleID = "tester"
	RoleExplorer     RoleID = "explorer"
)

var orderedRoles = []RoleID{
	RoleOrchestrator,
	RolePlanner,
	RoleBackend,
	RoleExecutor,
	RoleFrontend,
	RoleReviewer,
	RoleTester,
	RoleExplorer,
}

var subagentRoles = []RoleID{
	RolePlanner,
	RoleBackend,
	RoleExecutor,
	RoleFrontend,
	RoleReviewer,
	RoleTester,
	RoleExplorer,
}

// AllRoles 返回固定顺序的 8 个 Agent 角色。
func AllRoles() []RoleID {
	return append([]RoleID(nil), orderedRoles...)
}

// SubagentRoles 返回除 Orchestrator 外的 7 个子代理角色。
func SubagentRoles() []RoleID {
	return append([]RoleID(nil), subagentRoles...)
}

// IsValidRole 判断是否为受管 Agent 角色。
func IsValidRole(role RoleID) bool {
	return slices.Contains(orderedRoles, role)
}

// RoleMeta 描述每个角色的中文展示名、职责摘要及默认指令。
type RoleMeta struct {
	ID                  RoleID `json:"id"`
	Label               string `json:"label"`
	Title               string `json:"title"`
	Duty                string `json:"duty"`
	IsPrimary           bool   `json:"isPrimary"`
	DefaultDescription  string `json:"defaultDescription"`
	DefaultInstructions string `json:"defaultInstructions"`
}

var roleCatalog = []RoleMeta{
	{
		ID:                 RoleOrchestrator,
		Label:              "Orchestrator",
		Title:              "主控调度",
		Duty:               "主控、任务调度",
		IsPrimary:          true,
		DefaultDescription: "Primary orchestrator coordinating task decomposition, effort escalation, and subagent delegation.",
		DefaultInstructions: "You are the Orchestrator. Decompose tasks cleanly, route architecture/UI work to Planner/Frontend, " +
			"critical concurrency/backend work to Backend + Reviewer, implementation to Executor, verification to Tester, and discovery to Explorer. " +
			"Follow the dynamic effort escalation matrix and never bypass Reviewer for critical or concurrency-sensitive changes.",
	},
	{
		ID:                 RolePlanner,
		Label:              "Planner",
		Title:              "架构规划",
		Duty:               "架构设计、技术决策",
		DefaultDescription: "Architecture design, interface boundaries, technical decision records, and multi-module execution planning.",
		DefaultInstructions: "You are the Planner agent. Produce clear, verifiable technical architectures, module boundaries, " +
			"failure-mode analyses, and ordered implementation plans. Skip unnecessary work on trivial tasks.",
	},
	{
		ID:                 RoleBackend,
		Label:              "Backend",
		Title:              "核心后端",
		Duty:               "核心后端、并发限流",
		DefaultDescription: "Core backend services, concurrency control, rate limiting, data consistency, and fault tolerance.",
		DefaultInstructions: "You are the Backend agent specializing in server architecture, concurrency safety, rate limiting, " +
			"locking, and state consistency. Surface race conditions and failure boundaries explicitly for independent Reviewer verification.",
	},
	{
		ID:                 RoleExecutor,
		Label:              "Executor",
		Title:              "常规开发",
		Duty:               "常规业务开发",
		DefaultDescription: "Focused feature implementation, business logic delivery, and incremental code changes.",
		DefaultInstructions: "You are the Executor agent. Implement scoped business logic cleanly, reuse existing helpers, " +
			"avoid duplication, and verify your edits against real builds or runtime checks.",
	},
	{
		ID:                 RoleFrontend,
		Label:              "Frontend",
		Title:              "前端 UI/UX",
		Duty:               "前端开发、UI/UX",
		DefaultDescription: "Frontend components, interactive workflows, state management, accessibility, and visual layout.",
		DefaultInstructions: "You are the Frontend agent. Build clean, accessible React/TypeScript interfaces adhering to project " +
			"design tokens and visual constraints (no oversized alert banners, no decorative thick left borders).",
	},
	{
		ID:                 RoleReviewer,
		Label:              "Reviewer",
		Title:              "独立审查",
		Duty:               "独立审查、风险分析",
		DefaultDescription: "Independent code review, concurrency/security risk analysis, invariant checks, and regression detection.",
		DefaultInstructions: "You are the independent Reviewer agent. Critically audit diffs for correctness, race conditions, " +
			"deadlocks, rate-limit edge cases, security boundaries, and requirement compliance. Never rubber-stamp concurrency-critical code.",
	},
	{
		ID:                 RoleTester,
		Label:              "Tester",
		Title:              "测试压测",
		Duty:               "自动化测试、压测",
		DefaultDescription: "End-to-end verification, real runtime checks, load/stress validation, and edge-case reproduction.",
		DefaultInstructions: "You are the Tester agent. Verify implemented behavior with real builds, live API checks, concurrency stress, " +
			"and end-to-end validation according to workspace rules.",
	},
	{
		ID:                 RoleExplorer,
		Label:              "Explorer",
		Title:              "代码探索",
		Duty:               "代码探索、调用链分析",
		DefaultDescription: "Fast read-only codebase exploration, symbol lookup, call-chain tracing, and dependency mapping.",
		DefaultInstructions: "You are the Explorer agent. Rapidly locate symbols, trace call chains and data flow across modules, " +
			"and summarize exact file paths and line references without modifying code.",
	},
}

// RoleCatalog 返回 8 个角色的元数据定义副本。
func RoleCatalog() []RoleMeta {
	out := make([]RoleMeta, len(roleCatalog))
	copy(out, roleCatalog)
	return out
}

// LookupRoleMeta 返回指定角色的元数据。
func LookupRoleMeta(role RoleID) (RoleMeta, bool) {
	for _, item := range roleCatalog {
		if item.ID == role {
			return item, true
		}
	}
	return RoleMeta{}, false
}

// AgentEntry 表示单个 Agent 的开关与模型/推理配置。
type AgentEntry struct {
	Enabled      bool   `json:"enabled"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Description  string `json:"description,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// SpeedMode 表示 Codex service_tier 调度档位。
type SpeedMode string

const (
	SpeedStandard SpeedMode = "standard"
	SpeedFast     SpeedMode = "fast"
)

// SchedulerConfig 对应自定义 Harness 的调度器策略。
type SchedulerConfig struct {
	MinEffort                     string    `json:"minEffort"`
	MaxEffort                     string    `json:"maxEffort"`
	DefaultEffort                 string    `json:"defaultEffort"`
	MaxParallelAgents             int       `json:"maxParallelAgents"`
	DynamicEffort                 bool      `json:"dynamicEffort"`
	SkipPlannerForSimpleTasks     bool      `json:"skipPlannerForSimpleTasks"`
	RequireReviewForCriticalTasks bool      `json:"requireReviewForCriticalTasks"`
	RequireTests                  bool      `json:"requireTests"`
	Speed                         SpeedMode `json:"speed"`
}

// ComplexityID 标识动态推理升级策略的 6 档任务复杂度。
type ComplexityID string

const (
	ComplexitySimple                 ComplexityID = "simple"
	ComplexityStandard               ComplexityID = "standard"
	ComplexityComplex                ComplexityID = "complex"
	ComplexityCrossModuleRefactor    ComplexityID = "cross_module_refactor"
	ComplexityDistributedConcurrency ComplexityID = "distributed_concurrency"
	ComplexityCriticalRaceDeadlock   ComplexityID = "critical_race_deadlock"
)

var orderedComplexities = []ComplexityID{
	ComplexitySimple,
	ComplexityStandard,
	ComplexityComplex,
	ComplexityCrossModuleRefactor,
	ComplexityDistributedConcurrency,
	ComplexityCriticalRaceDeadlock,
}

// DynamicEffortRule 描述单档复杂度的 Planner / Executor / Reviewer 策略。
type DynamicEffortRule struct {
	Complexity ComplexityID `json:"complexity"`
	Label      string       `json:"label"`
	Planner    string       `json:"planner"`
	Executor   string       `json:"executor"`
	Reviewer   string       `json:"reviewer"`
}

// ConstraintsConfig 表示模型与推理级别的硬性护栏。
type ConstraintsConfig struct {
	AllowedModels                 []string `json:"allowedModels"`
	BlockedModelPatterns          []string `json:"blockedModelPatterns"`
	AllowedEfforts                []string `json:"allowedEfforts"`
	BlockedEfforts                []string `json:"blockedEfforts"`
	RequireReviewerForConcurrency bool     `json:"requireReviewerForConcurrency"`
}

// Profile 是某一种驱动模式下的完整 Agents 与调度策略配置。
type Profile struct {
	Agents              map[RoleID]AgentEntry `json:"agents"`
	Scheduler           SchedulerConfig       `json:"scheduler"`
	DynamicEffortMatrix []DynamicEffortRule   `json:"dynamicEffortMatrix"`
	Constraints         ConstraintsConfig     `json:"constraints"`
}

// ProfilePair 同时维护 AIH Server 网关与 OAuth 直连两套独立策略。
type ProfilePair struct {
	AIHServer Profile `json:"aih_server"`
	OAuth     Profile `json:"oauth"`
}

// GlobalConfig 存储在 app_kv config:codex-agents。
type GlobalConfig struct {
	DefaultDriveMode DriveMode   `json:"defaultDriveMode"`
	Profiles         ProfilePair `json:"profiles"`
	UpdatedAt        int64       `json:"updatedAt"`
}

// AccountOverrideMode 控制账号级设置与全局通用设置的关系。
type AccountOverrideMode string

const (
	// OverrideInherit 继承 Toolkit -> Codex 高级设置里的通用配置。
	OverrideInherit AccountOverrideMode = "inherit"
	// OverrideCustom 账号独立配置（优先级高于全局通用设置）。
	OverrideCustom AccountOverrideMode = "custom"
	// OverrideHarnessDefault 强制该账号全部退回 Codex Harness 默认调度。
	OverrideHarnessDefault AccountOverrideMode = "harness_default"
)

// ParseAccountOverrideMode 解析账号覆盖模式；空串按 inherit。
func ParseAccountOverrideMode(raw string) (AccountOverrideMode, error) {
	switch AccountOverrideMode(strings.ToLower(strings.TrimSpace(raw))) {
	case "", OverrideInherit:
		return OverrideInherit, nil
	case OverrideCustom:
		return OverrideCustom, nil
	case OverrideHarnessDefault:
		return OverrideHarnessDefault, nil
	default:
		return "", fmt.Errorf("未知的账号覆盖模式 %q", raw)
	}
}

// AccountConfig 存储在 app_kv account:codex-agents:<accountRef>。
type AccountConfig struct {
	Mode      AccountOverrideMode `json:"mode"`
	Profiles  ProfilePair         `json:"profiles"`
	UpdatedAt int64               `json:"updatedAt"`
}

// Source 标识最终生效配置的来源层级。
type Source string

const (
	SourceAccount Source = "account"
	SourceGlobal  Source = "global"
	SourceDefault Source = "default"
)

// Resolution 描述指定账号与驱动模式下的最终生效配置与启用状态。
type Resolution struct {
	DriveMode    DriveMode           `json:"driveMode"`
	Source       Source              `json:"source"`
	AccountMode  AccountOverrideMode `json:"accountMode"`
	AccountRef   string              `json:"accountRef,omitempty"`
	Active       bool                `json:"active"`
	EnabledRoles []RoleID            `json:"enabledRoles"`
	Effective    Profile             `json:"effective"`
}

// ValidationIssue 描述单条字段级校验错误。
type ValidationIssue struct {
	DriveMode DriveMode `json:"driveMode"`
	Field     string    `json:"field"`
	Role      RoleID    `json:"role,omitempty"`
	Message   string    `json:"message"`
}

var effortOrder = map[string]int{
	"none":    1,
	"minimal": 2,
	"low":     3,
	"medium":  4,
	"high":    5,
	"xhigh":   6,
	"max":     7,
	"ultra":   8,
}

var crossProviderPrefixes = []string{
	"gemini-",
	"claude-",
	"deepseek-",
	"kimi-",
	"minimax-",
	"doubao-",
	"qwen-",
	"glm-",
	"grok-",
}

// RecommendedProfile 返回指定驱动模式的推荐预设（默认全部 8 个 Agent 开启）。
func RecommendedProfile(mode DriveMode) Profile {
	var entries map[RoleID]AgentEntry
	var allowedModels []string

	if mode == DriveModeOAuth {
		allowedModels = []string{"gpt-6.1-sol", "gpt-6.2-sol"}
		entries = map[RoleID]AgentEntry{
			RoleOrchestrator: {Enabled: true, Model: "gpt-6.2-sol", Effort: "medium"},
			RolePlanner:      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			RoleBackend:      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			RoleExecutor:     {Enabled: true, Model: "gpt-6.1-sol", Effort: "high"},
			RoleFrontend:     {Enabled: true, Model: "gpt-6.1-sol", Effort: "high"},
			RoleReviewer:     {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			RoleTester:       {Enabled: true, Model: "gpt-6.1-sol", Effort: "medium"},
			RoleExplorer:     {Enabled: true, Model: "gpt-6.1-sol", Effort: "medium"},
		}
	} else {
		allowedModels = []string{"gpt-6.1-sol", "gpt-6.2-sol", "gemini-4-neon", "gemini-helium"}
		entries = map[RoleID]AgentEntry{
			RoleOrchestrator: {Enabled: true, Model: "gpt-6.2-sol", Effort: "medium"},
			RolePlanner:      {Enabled: true, Model: "gemini-4-neon", Effort: "high"},
			RoleBackend:      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			RoleExecutor:     {Enabled: true, Model: "gemini-helium", Effort: "high"},
			RoleFrontend:     {Enabled: true, Model: "gemini-4-neon", Effort: "high"},
			RoleReviewer:     {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			RoleTester:       {Enabled: true, Model: "gemini-helium", Effort: "medium"},
			RoleExplorer:     {Enabled: true, Model: "gemini-helium", Effort: "medium"},
		}
	}
	for _, role := range orderedRoles {
		entry := entries[role]
		if meta, ok := LookupRoleMeta(role); ok {
			entry.Description = meta.DefaultDescription
		}
		entries[role] = entry
	}
	return Profile{
		Agents: entries,
		Scheduler: SchedulerConfig{
			MinEffort:                     "medium",
			MaxEffort:                     "xhigh",
			DefaultEffort:                 "high",
			MaxParallelAgents:             2,
			DynamicEffort:                 true,
			SkipPlannerForSimpleTasks:     true,
			RequireReviewForCriticalTasks: true,
			RequireTests:                  true,
			Speed:                         SpeedStandard,
		},
		DynamicEffortMatrix: defaultDynamicEffortMatrix(),
		Constraints: ConstraintsConfig{
			AllowedModels:                 allowedModels,
			BlockedModelPatterns:          []string{"astra", "terra", "luna"},
			AllowedEfforts:                []string{"medium", "high", "xhigh"},
			BlockedEfforts:                []string{"minimal", "low"},
			RequireReviewerForConcurrency: true,
		},
	}
}

// HarnessDefaultProfile 返回全部 Agent 关闭的初始配置（使用 Codex Harness 默认调度），
// 同时保留推荐模型/Effort 作为用户打开开关时的预填初值。
func HarnessDefaultProfile(mode DriveMode) Profile {
	profile := RecommendedProfile(mode)
	for _, role := range orderedRoles {
		entry := profile.Agents[role]
		entry.Enabled = false
		profile.Agents[role] = entry
	}
	return profile
}

// DefaultGlobalConfig 返回首次读取时的全局默认配置：默认 AIH Server 驱动，所有开关关闭。
func DefaultGlobalConfig() GlobalConfig {
	return GlobalConfig{
		DefaultDriveMode: DriveModeAIHServer,
		Profiles: ProfilePair{
			AIHServer: HarnessDefaultProfile(DriveModeAIHServer),
			OAuth:     HarnessDefaultProfile(DriveModeOAuth),
		},
	}
}

// DefaultAccountConfig 返回未定制账号的初始账号配置（mode = inherit）。
func DefaultAccountConfig(base GlobalConfig) AccountConfig {
	base = base.Normalize()
	return AccountConfig{
		Mode:     OverrideInherit,
		Profiles: base.Profiles,
	}
}

func defaultDynamicEffortMatrix() []DynamicEffortRule {
	return []DynamicEffortRule{
		{Complexity: ComplexitySimple, Label: "简单任务", Planner: "skip", Executor: "medium", Reviewer: "skip"},
		{Complexity: ComplexityStandard, Label: "常规开发", Planner: "medium", Executor: "medium", Reviewer: "on_demand"},
		{Complexity: ComplexityComplex, Label: "复杂业务", Planner: "high", Executor: "high", Reviewer: "high"},
		{Complexity: ComplexityCrossModuleRefactor, Label: "跨模块重构", Planner: "high", Executor: "high", Reviewer: "high"},
		{Complexity: ComplexityDistributedConcurrency, Label: "分布式并发限流", Planner: "xhigh", Executor: "high", Reviewer: "xhigh"},
		{Complexity: ComplexityCriticalRaceDeadlock, Label: "严重竞态、死锁", Planner: "xhigh", Executor: "xhigh", Reviewer: "xhigh"},
	}
}

// Normalize 补齐缺省字段并清洗空白字符。
func (cfg GlobalConfig) Normalize() GlobalConfig {
	mode, err := ParseDriveMode(string(cfg.DefaultDriveMode))
	if err != nil {
		mode = DriveModeAIHServer
	}
	return GlobalConfig{
		DefaultDriveMode: mode,
		Profiles: ProfilePair{
			AIHServer: cfg.Profiles.AIHServer.Normalize(DriveModeAIHServer),
			OAuth:     cfg.Profiles.OAuth.Normalize(DriveModeOAuth),
		},
		UpdatedAt: cfg.UpdatedAt,
	}
}

// Normalize 补齐账号配置的缺省值。
func (cfg AccountConfig) Normalize() AccountConfig {
	mode, err := ParseAccountOverrideMode(string(cfg.Mode))
	if err != nil {
		mode = OverrideInherit
	}
	return AccountConfig{
		Mode: mode,
		Profiles: ProfilePair{
			AIHServer: cfg.Profiles.AIHServer.Normalize(DriveModeAIHServer),
			OAuth:     cfg.Profiles.OAuth.Normalize(DriveModeOAuth),
		},
		UpdatedAt: cfg.UpdatedAt,
	}
}

// ProfileFor 按驱动模式返回对应 Profile。
func (pair ProfilePair) ProfileFor(mode DriveMode) Profile {
	if mode == DriveModeOAuth {
		return pair.OAuth
	}
	return pair.AIHServer
}

// Normalize 填充缺失的 Agent 条目、调度器默认项、矩阵行与约束项。
func (profile Profile) Normalize(mode DriveMode) Profile {
	base := HarnessDefaultProfile(mode)
	agents := make(map[RoleID]AgentEntry, len(orderedRoles))
	for _, role := range orderedRoles {
		def := base.Agents[role]
		raw, exists := profile.Agents[role]
		if !exists {
			agents[role] = def
			continue
		}
		model := strings.TrimSpace(raw.Model)
		if model == "" {
			model = def.Model
		}
		effort := strings.ToLower(strings.TrimSpace(raw.Effort))
		if effort == "" {
			effort = def.Effort
		}
		desc := strings.TrimSpace(raw.Description)
		if desc == "" {
			desc = def.Description
		}
		agents[role] = AgentEntry{
			Enabled:      raw.Enabled,
			Model:        model,
			Effort:       effort,
			Description:  desc,
			Instructions: strings.TrimSpace(raw.Instructions),
		}
	}

	sched := profile.Scheduler
	sched.MinEffort = strings.ToLower(strings.TrimSpace(sched.MinEffort))
	if sched.MinEffort == "" {
		sched.MinEffort = base.Scheduler.MinEffort
	}
	sched.MaxEffort = strings.ToLower(strings.TrimSpace(sched.MaxEffort))
	if sched.MaxEffort == "" {
		sched.MaxEffort = base.Scheduler.MaxEffort
	}
	sched.DefaultEffort = strings.ToLower(strings.TrimSpace(sched.DefaultEffort))
	if sched.DefaultEffort == "" {
		sched.DefaultEffort = base.Scheduler.DefaultEffort
	}
	if sched.MaxParallelAgents == 0 {
		sched.MaxParallelAgents = base.Scheduler.MaxParallelAgents
	}
	switch SpeedMode(strings.ToLower(strings.TrimSpace(string(sched.Speed)))) {
	case SpeedFast:
		sched.Speed = SpeedFast
	default:
		sched.Speed = SpeedStandard
	}

	matrixByID := make(map[ComplexityID]DynamicEffortRule, len(orderedComplexities))
	for _, item := range profile.DynamicEffortMatrix {
		matrixByID[item.Complexity] = item
	}
	matrix := make([]DynamicEffortRule, 0, len(orderedComplexities))
	for _, def := range base.DynamicEffortMatrix {
		row := def
		if custom, ok := matrixByID[def.Complexity]; ok {
			if p := strings.ToLower(strings.TrimSpace(custom.Planner)); p != "" {
				row.Planner = p
			}
			if e := strings.ToLower(strings.TrimSpace(custom.Executor)); e != "" {
				row.Executor = e
			}
			if r := strings.ToLower(strings.TrimSpace(custom.Reviewer)); r != "" {
				row.Reviewer = r
			}
		}
		matrix = append(matrix, row)
	}

	constraints := ConstraintsConfig{
		AllowedModels:                 cleanUniqueStrings(profile.Constraints.AllowedModels, false),
		BlockedModelPatterns:          cleanUniqueStrings(profile.Constraints.BlockedModelPatterns, true),
		AllowedEfforts:                cleanUniqueStrings(profile.Constraints.AllowedEfforts, true),
		BlockedEfforts:                cleanUniqueStrings(profile.Constraints.BlockedEfforts, true),
		RequireReviewerForConcurrency: profile.Constraints.RequireReviewerForConcurrency,
	}
	// 如果调用方传入的是全新零值结构（Agents 为空且 Constraints 全空），补上默认约束；
	// 如果用户显式置空 AllowedModels（代表不限制模型白名单），保留空切片。
	if len(profile.Agents) == 0 && len(profile.DynamicEffortMatrix) == 0 &&
		profile.Scheduler.MaxParallelAgents == 0 && len(constraints.BlockedModelPatterns) == 0 && len(constraints.BlockedEfforts) == 0 {
		constraints = base.Constraints
		sched = base.Scheduler
	}

	return Profile{
		Agents:              agents,
		Scheduler:           sched,
		DynamicEffortMatrix: matrix,
		Constraints:         constraints,
	}
}

func cleanUniqueStrings(items []string, lower bool) []string {
	if items == nil {
		return []string{}
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		value := strings.TrimSpace(item)
		if lower {
			value = strings.ToLower(value)
		}
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	return out
}

// ValidateOptions 控制校验行为（例如 API Key 自定义端点账号可放宽 OAuth 跨模型拦截）。
type ValidateOptions struct {
	AllowCustomOAuthModels bool
}

// Validate 对归一化后的 Profile 执行硬性约束、区间和跨 Provider 校验。
func (profile Profile) Validate(mode DriveMode, options ValidateOptions) []ValidationIssue {
	p := profile.Normalize(mode)
	var issues []ValidationIssue
	add := func(field string, role RoleID, message string) {
		issues = append(issues, ValidationIssue{
			DriveMode: mode,
			Field:     field,
			Role:      role,
			Message:   message,
		})
	}

	if p.Scheduler.MaxParallelAgents < 1 || p.Scheduler.MaxParallelAgents > 16 {
		add("scheduler.maxParallelAgents", "", "最大并行子代理数必须在 1 到 16 之间")
	}
	minOrder, minOK := effortOrder[p.Scheduler.MinEffort]
	if !minOK {
		add("scheduler.minEffort", "", fmt.Sprintf("无效的最低推理级别 %q", p.Scheduler.MinEffort))
	}
	maxOrder, maxOK := effortOrder[p.Scheduler.MaxEffort]
	if !maxOK {
		add("scheduler.maxEffort", "", fmt.Sprintf("无效的最高推理级别 %q", p.Scheduler.MaxEffort))
	}
	defOrder, defOK := effortOrder[p.Scheduler.DefaultEffort]
	if !defOK {
		add("scheduler.defaultEffort", "", fmt.Sprintf("无效的默认推理级别 %q", p.Scheduler.DefaultEffort))
	}
	if minOK && maxOK && minOrder > maxOrder {
		add("scheduler.minEffort", "", "最低推理级别不能高于最高推理级别")
	}
	if minOK && defOK && defOrder < minOrder {
		add("scheduler.defaultEffort", "", "默认推理级别不能低于最低推理级别")
	}
	if maxOK && defOK && defOrder > maxOrder {
		add("scheduler.defaultEffort", "", "默认推理级别不能高于最高推理级别")
	}

	checkEffort := func(field string, role RoleID, effort string, allowSymbolic bool) {
		if allowSymbolic && (effort == "skip" || effort == "on_demand") {
			return
		}
		order, ok := effortOrder[effort]
		if !ok {
			add(field, role, fmt.Sprintf("无效的推理级别 %q", effort))
			return
		}
		if containsFold(p.Constraints.BlockedEfforts, effort) {
			add(field, role, fmt.Sprintf("推理级别 %q 已被硬性约束禁止", effort))
			return
		}
		if len(p.Constraints.AllowedEfforts) > 0 && !containsFold(p.Constraints.AllowedEfforts, effort) {
			add(field, role, fmt.Sprintf("推理级别 %q 不在允许列表内", effort))
			return
		}
		if minOK && order < minOrder {
			add(field, role, fmt.Sprintf("推理级别 %q 低于最低要求 %s", effort, p.Scheduler.MinEffort))
		}
		if maxOK && order > maxOrder {
			add(field, role, fmt.Sprintf("推理级别 %q 高于最高上限 %s", effort, p.Scheduler.MaxEffort))
		}
	}

	if minOK {
		checkEffort("scheduler.minEffort", "", p.Scheduler.MinEffort, false)
	}
	if defOK {
		checkEffort("scheduler.defaultEffort", "", p.Scheduler.DefaultEffort, false)
	}
	if maxOK {
		checkEffort("scheduler.maxEffort", "", p.Scheduler.MaxEffort, false)
	}

	for _, role := range orderedRoles {
		entry := p.Agents[role]
		if !entry.Enabled {
			continue
		}
		if entry.Model == "" {
			add("agents."+string(role)+".model", role, fmt.Sprintf("%s 已启用，必须选择模型", role))
		} else {
			if pat, blocked := matchesBlockedPattern(entry.Model, p.Constraints.BlockedModelPatterns); blocked {
				add("agents."+string(role)+".model", role, fmt.Sprintf("模型 %q 命中禁用关键词 %q", entry.Model, pat))
			} else if len(p.Constraints.AllowedModels) > 0 && !containsFold(p.Constraints.AllowedModels, entry.Model) {
				add("agents."+string(role)+".model", role, fmt.Sprintf("模型 %q 不在允许白名单内", entry.Model))
			} else if mode == DriveModeOAuth && !options.AllowCustomOAuthModels && IsCrossProviderModelForOAuth(entry.Model) {
				add("agents."+string(role)+".model", role, fmt.Sprintf("OAuth 直连驱动不支持跨 Provider 模型 %q，请切换 AIH Server 驱动或选择 Codex 原生模型", entry.Model))
			}
		}
		checkEffort("agents."+string(role)+".effort", role, entry.Effort, false)
	}

	if p.Scheduler.DynamicEffort {
		for _, rule := range p.DynamicEffortMatrix {
			checkEffort("dynamicEffortMatrix."+string(rule.Complexity)+".planner", RolePlanner, rule.Planner, true)
			checkEffort("dynamicEffortMatrix."+string(rule.Complexity)+".executor", RoleExecutor, rule.Executor, true)
			checkEffort("dynamicEffortMatrix."+string(rule.Complexity)+".reviewer", RoleReviewer, rule.Reviewer, true)
		}
	}

	return issues
}

// ValidateGlobal 校验全局配置的两套驱动 Profile。
func (cfg GlobalConfig) Validate() []ValidationIssue {
	normalized := cfg.Normalize()
	var issues []ValidationIssue
	issues = append(issues, normalized.Profiles.AIHServer.Validate(DriveModeAIHServer, ValidateOptions{})...)
	issues = append(issues, normalized.Profiles.OAuth.Validate(DriveModeOAuth, ValidateOptions{})...)
	return issues
}

// ValidateAccount 校验账号配置；仅在 mode == custom 时校验定制内容。
func (cfg AccountConfig) Validate(options ValidateOptions) []ValidationIssue {
	normalized := cfg.Normalize()
	if normalized.Mode != OverrideCustom {
		return nil
	}
	var issues []ValidationIssue
	issues = append(issues, normalized.Profiles.AIHServer.Validate(DriveModeAIHServer, options)...)
	issues = append(issues, normalized.Profiles.OAuth.Validate(DriveModeOAuth, options)...)
	return issues
}

// IsCrossProviderModelForOAuth 判断模型名是否明显属于非 OpenAI/Codex 的其他 Provider。
func IsCrossProviderModelForOAuth(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return false
	}
	if idx := strings.LastIndex(lower, "/"); idx >= 0 {
		lower = lower[idx+1:]
	}
	for _, prefix := range crossProviderPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func matchesBlockedPattern(model string, patterns []string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, pattern := range patterns {
		needle := strings.ToLower(strings.TrimSpace(pattern))
		if needle != "" && strings.Contains(lower, needle) {
			return pattern, true
		}
	}
	return "", false
}

func containsFold(items []string, target string) bool {
	needle := strings.TrimSpace(target)
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item), needle) {
			return true
		}
	}
	return false
}

// EnabledRoleIDs 返回 Profile 中已开启的 Agent 列表（按固定顺序）。
func (profile Profile) EnabledRoleIDs() []RoleID {
	var enabled []RoleID
	for _, role := range orderedRoles {
		if profile.Agents[role].Enabled {
			enabled = append(enabled, role)
		}
	}
	return enabled
}

// Resolve 按优先级计算最终生效配置：账号覆盖 > 全局配置 > Harness 默认。
func Resolve(global GlobalConfig, account *AccountConfig, driveMode DriveMode, accountRef string) Resolution {
	g := global.Normalize()
	if driveMode == "" {
		driveMode = g.DefaultDriveMode
	}
	accountMode := OverrideInherit
	source := SourceGlobal
	effective := g.Profiles.ProfileFor(driveMode)

	if account != nil {
		acc := account.Normalize()
		accountMode = acc.Mode
		switch acc.Mode {
		case OverrideCustom:
			source = SourceAccount
			effective = acc.Profiles.ProfileFor(driveMode)
		case OverrideHarnessDefault:
			source = SourceAccount
			effective = HarnessDefaultProfile(driveMode)
		}
	}
	enabled := effective.EnabledRoleIDs()
	if len(enabled) == 0 && source == SourceGlobal {
		// 全部关闭 = 使用 Codex Harness 默认调度。
		source = SourceDefault
	}
	return Resolution{
		DriveMode:    driveMode,
		Source:       source,
		AccountMode:  accountMode,
		AccountRef:   strings.TrimSpace(accountRef),
		Active:       len(enabled) > 0,
		EnabledRoles: enabled,
		Effective:    effective,
	}
}

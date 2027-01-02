package requirements

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// OrchestrationMode controls how the requirements scheduler coordinates agents.
type OrchestrationMode string

const (
	OrchestrationModeSingle       OrchestrationMode = "single"
	OrchestrationModeInheritCodex OrchestrationMode = "inherit_codex"
	OrchestrationModeCustom       OrchestrationMode = "custom"
)

const (
	OrchestrationDriveAIHServer = "aih_server"
	OrchestrationDriveOAuth     = "oauth"
)

// OrchestrationRoleIDs lists the 8 standard multi-agent roles in fixed order,
// matching internal/runtime/codexagents so the UI editor can be reused verbatim.
var OrchestrationRoleIDs = []string{
	"orchestrator",
	"planner",
	"backend",
	"executor",
	"frontend",
	"reviewer",
	"tester",
	"explorer",
}

var orchestrationRoleDuty = map[string]string{
	"orchestrator": "主控、任务调度",
	"planner":      "架构设计、技术决策",
	"backend":      "核心后端、并发限流",
	"executor":     "常规业务开发",
	"frontend":     "前端开发、UI/UX",
	"reviewer":     "独立审查、风险分析",
	"tester":       "自动化测试、压测",
	"explorer":     "代码探索、调用链分析",
}

var orchestrationEffortOrder = map[string]int{
	"none":    1,
	"minimal": 2,
	"low":     3,
	"medium":  4,
	"high":    5,
	"xhigh":   6,
	"max":     7,
	"ultra":   8,
}

var orchestrationCrossProviderPrefixes = []string{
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

// OrchestrationAgentEntry mirrors codexagents.AgentEntry JSON fields.
type OrchestrationAgentEntry struct {
	Enabled      bool   `json:"enabled"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Description  string `json:"description,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// OrchestrationSchedulerPolicy mirrors codexagents.SchedulerConfig JSON fields.
type OrchestrationSchedulerPolicy struct {
	MinEffort                     string `json:"minEffort"`
	MaxEffort                     string `json:"maxEffort"`
	DefaultEffort                 string `json:"defaultEffort"`
	MaxParallelAgents             int    `json:"maxParallelAgents"`
	DynamicEffort                 bool   `json:"dynamicEffort"`
	SkipPlannerForSimpleTasks     bool   `json:"skipPlannerForSimpleTasks"`
	RequireReviewForCriticalTasks bool   `json:"requireReviewForCriticalTasks"`
	RequireTests                  bool   `json:"requireTests"`
	Speed                         string `json:"speed"`
}

// OrchestrationDynamicEffortRule mirrors codexagents.DynamicEffortRule JSON fields.
type OrchestrationDynamicEffortRule struct {
	Complexity string `json:"complexity"`
	Label      string `json:"label"`
	Planner    string `json:"planner"`
	Executor   string `json:"executor"`
	Reviewer   string `json:"reviewer"`
}

// OrchestrationProfile mirrors codexagents.Profile JSON fields.
type OrchestrationProfile struct {
	Agents              map[string]OrchestrationAgentEntry `json:"agents"`
	Scheduler           OrchestrationSchedulerPolicy       `json:"scheduler"`
	DynamicEffortMatrix []OrchestrationDynamicEffortRule   `json:"dynamicEffortMatrix"`
}

// OrchestrationProfilePair mirrors codexagents.ProfilePair JSON fields.
type OrchestrationProfilePair struct {
	AIHServer OrchestrationProfile `json:"aih_server"`
	OAuth     OrchestrationProfile `json:"oauth"`
}

// SchedulerOrchestration defines multi-agent orchestration settings attached to
// the requirements scheduler.
type SchedulerOrchestration struct {
	Mode      OrchestrationMode        `json:"mode"`
	DriveMode string                   `json:"driveMode"`
	Profiles  OrchestrationProfilePair `json:"profiles"`
}

func defaultOrchestrationMatrix() []OrchestrationDynamicEffortRule {
	return []OrchestrationDynamicEffortRule{
		{Complexity: "simple", Label: "简单任务", Planner: "skip", Executor: "medium", Reviewer: "skip"},
		{Complexity: "standard", Label: "常规开发", Planner: "medium", Executor: "medium", Reviewer: "on_demand"},
		{Complexity: "complex", Label: "复杂业务", Planner: "high", Executor: "high", Reviewer: "high"},
		{Complexity: "cross_module_refactor", Label: "跨模块重构", Planner: "high", Executor: "high", Reviewer: "high"},
		{Complexity: "distributed_concurrency", Label: "分布式并发限流", Planner: "xhigh", Executor: "high", Reviewer: "xhigh"},
		{Complexity: "critical_race_deadlock", Label: "严重竞态、死锁", Planner: "xhigh", Executor: "xhigh", Reviewer: "xhigh"},
	}
}

func defaultOrchestrationDescription(role string) string {
	switch role {
	case "orchestrator":
		return "Primary orchestrator coordinating task decomposition, effort escalation, and subagent delegation."
	case "planner":
		return "Architecture design, interface boundaries, technical decision records, and multi-module execution planning."
	case "backend":
		return "Core backend services, concurrency control, rate limiting, data consistency, and fault tolerance."
	case "executor":
		return "Focused feature implementation, business logic delivery, and incremental code changes."
	case "frontend":
		return "Frontend components, interactive workflows, state management, accessibility, and visual layout."
	case "reviewer":
		return "Independent code review, concurrency/security risk analysis, invariant checks, and regression detection."
	case "tester":
		return "End-to-end verification, real runtime checks, load/stress validation, and edge-case reproduction."
	case "explorer":
		return "Fast read-only codebase exploration, symbol lookup, call-chain tracing, and dependency mapping."
	default:
		return ""
	}
}

// RecommendedOrchestrationProfile returns the recommended 8-agent orchestration preset.
func RecommendedOrchestrationProfile(driveMode string) OrchestrationProfile {
	var agents map[string]OrchestrationAgentEntry
	if strings.EqualFold(strings.TrimSpace(driveMode), OrchestrationDriveOAuth) {
		agents = map[string]OrchestrationAgentEntry{
			"orchestrator": {Enabled: true, Model: "gpt-6.2-sol", Effort: "medium"},
			"planner":      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			"backend":      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			"executor":     {Enabled: true, Model: "gpt-6.1-sol", Effort: "high"},
			"frontend":     {Enabled: true, Model: "gpt-6.1-sol", Effort: "high"},
			"reviewer":     {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			"tester":       {Enabled: true, Model: "gpt-6.1-sol", Effort: "medium"},
			"explorer":     {Enabled: true, Model: "gpt-6.1-sol", Effort: "medium"},
		}
	} else {
		agents = map[string]OrchestrationAgentEntry{
			"orchestrator": {Enabled: true, Model: "gpt-6.2-sol", Effort: "medium"},
			"planner":      {Enabled: true, Model: "gemini-4-neon", Effort: "high"},
			"backend":      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			"executor":     {Enabled: true, Model: "gemini-helium", Effort: "high"},
			"frontend":     {Enabled: true, Model: "gemini-4-neon", Effort: "high"},
			"reviewer":     {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
			"tester":       {Enabled: true, Model: "gemini-helium", Effort: "medium"},
			"explorer":     {Enabled: true, Model: "gemini-helium", Effort: "medium"},
		}
	}
	for _, role := range OrchestrationRoleIDs {
		entry := agents[role]
		entry.Description = defaultOrchestrationDescription(role)
		agents[role] = entry
	}
	return OrchestrationProfile{
		Agents: agents,
		Scheduler: OrchestrationSchedulerPolicy{
			MinEffort:                     "medium",
			MaxEffort:                     "xhigh",
			DefaultEffort:                 "high",
			MaxParallelAgents:             2,
			DynamicEffort:                 true,
			SkipPlannerForSimpleTasks:     true,
			RequireReviewForCriticalTasks: true,
			RequireTests:                  true,
			Speed:                         "standard",
		},
		DynamicEffortMatrix: defaultOrchestrationMatrix(),
	}
}

// HarnessDefaultOrchestrationProfile returns a profile with all 8 agent toggles off.
func HarnessDefaultOrchestrationProfile(driveMode string) OrchestrationProfile {
	profile := RecommendedOrchestrationProfile(driveMode)
	for _, role := range OrchestrationRoleIDs {
		entry := profile.Agents[role]
		entry.Enabled = false
		profile.Agents[role] = entry
	}
	return profile
}

// DefaultSchedulerOrchestration returns the default orchestration configuration (single mode).
func DefaultSchedulerOrchestration() *SchedulerOrchestration {
	return &SchedulerOrchestration{
		Mode:      OrchestrationModeSingle,
		DriveMode: OrchestrationDriveAIHServer,
		Profiles: OrchestrationProfilePair{
			AIHServer: HarnessDefaultOrchestrationProfile(OrchestrationDriveAIHServer),
			OAuth:     HarnessDefaultOrchestrationProfile(OrchestrationDriveOAuth),
		},
	}
}

func normalizeOrchestrationDriveMode(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), OrchestrationDriveOAuth) {
		return OrchestrationDriveOAuth
	}
	return OrchestrationDriveAIHServer
}

func normalizeOrchestrationMode(raw OrchestrationMode) OrchestrationMode {
	switch OrchestrationMode(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case OrchestrationModeInheritCodex:
		return OrchestrationModeInheritCodex
	case OrchestrationModeCustom:
		return OrchestrationModeCustom
	default:
		return OrchestrationModeSingle
	}
}

// Normalized returns a normalized deep copy of the orchestration configuration.
func (o *SchedulerOrchestration) Normalized() *SchedulerOrchestration {
	if o == nil {
		return nil
	}
	return &SchedulerOrchestration{
		Mode:      normalizeOrchestrationMode(o.Mode),
		DriveMode: normalizeOrchestrationDriveMode(o.DriveMode),
		Profiles: OrchestrationProfilePair{
			AIHServer: o.Profiles.AIHServer.Normalized(OrchestrationDriveAIHServer),
			OAuth:     o.Profiles.OAuth.Normalized(OrchestrationDriveOAuth),
		},
	}
}

// Normalized fills missing roles, policy fields, and dynamic effort matrix rows.
func (p OrchestrationProfile) Normalized(driveMode string) OrchestrationProfile {
	base := HarnessDefaultOrchestrationProfile(driveMode)
	agents := make(map[string]OrchestrationAgentEntry, len(OrchestrationRoleIDs))
	for _, role := range OrchestrationRoleIDs {
		def := base.Agents[role]
		raw, exists := p.Agents[role]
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
		agents[role] = OrchestrationAgentEntry{
			Enabled:      raw.Enabled,
			Model:        model,
			Effort:       effort,
			Description:  desc,
			Instructions: strings.TrimSpace(raw.Instructions),
		}
	}
	sched := p.Scheduler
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
	if strings.EqualFold(strings.TrimSpace(sched.Speed), "fast") {
		sched.Speed = "fast"
	} else {
		sched.Speed = "standard"
	}
	byID := make(map[string]OrchestrationDynamicEffortRule, len(p.DynamicEffortMatrix))
	for _, row := range p.DynamicEffortMatrix {
		byID[strings.TrimSpace(row.Complexity)] = row
	}
	matrix := make([]OrchestrationDynamicEffortRule, 0, len(base.DynamicEffortMatrix))
	for _, def := range base.DynamicEffortMatrix {
		row := def
		if custom, ok := byID[def.Complexity]; ok {
			if v := strings.ToLower(strings.TrimSpace(custom.Planner)); v != "" {
				row.Planner = v
			}
			if v := strings.ToLower(strings.TrimSpace(custom.Executor)); v != "" {
				row.Executor = v
			}
			if v := strings.ToLower(strings.TrimSpace(custom.Reviewer)); v != "" {
				row.Reviewer = v
			}
		}
		matrix = append(matrix, row)
	}
	if len(p.Agents) == 0 && len(p.DynamicEffortMatrix) == 0 && p.Scheduler.MaxParallelAgents == 0 {
		sched = base.Scheduler
	}
	return OrchestrationProfile{
		Agents:              agents,
		Scheduler:           sched,
		DynamicEffortMatrix: matrix,
	}
}

// ActiveProfile returns the normalized drive mode and its profile.
func (o *SchedulerOrchestration) ActiveProfile() (string, OrchestrationProfile) {
	if o == nil {
		return OrchestrationDriveAIHServer, HarnessDefaultOrchestrationProfile(OrchestrationDriveAIHServer)
	}
	drive := normalizeOrchestrationDriveMode(o.DriveMode)
	if drive == OrchestrationDriveOAuth {
		return drive, o.Profiles.OAuth.Normalized(OrchestrationDriveOAuth)
	}
	return drive, o.Profiles.AIHServer.Normalized(OrchestrationDriveAIHServer)
}

// EnabledRoles returns the enabled agent role IDs in canonical order.
func (p OrchestrationProfile) EnabledRoles() []string {
	var out []string
	for _, role := range OrchestrationRoleIDs {
		if p.Agents[role].Enabled {
			out = append(out, role)
		}
	}
	return out
}

// RoleModelSummary returns role -> "model · effort" for all enabled roles.
func (p OrchestrationProfile) RoleModelSummary() map[string]string {
	out := make(map[string]string)
	for _, role := range OrchestrationRoleIDs {
		entry := p.Agents[role]
		if !entry.Enabled {
			continue
		}
		model := strings.TrimSpace(entry.Model)
		effort := strings.TrimSpace(entry.Effort)
		if model != "" && effort != "" {
			out[role] = model + " · " + effort
		} else if model != "" {
			out[role] = model
		} else {
			out[role] = effort
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isCrossProviderModelForOAuth(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return false
	}
	if idx := strings.LastIndex(lower, "/"); idx >= 0 {
		lower = lower[idx+1:]
	}
	for _, prefix := range orchestrationCrossProviderPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// Validate validates orchestration settings. Only custom mode enforces both
// aih_server and oauth profile constraints so single/inherit modes stay lightweight.
func (o *SchedulerOrchestration) Validate(embeddedEfforts map[string]string) error {
	if o == nil {
		return nil
	}
	rawMode := strings.ToLower(strings.TrimSpace(string(o.Mode)))
	if rawMode != "" && !slices.Contains([]string{
		string(OrchestrationModeSingle),
		string(OrchestrationModeInheritCodex),
		string(OrchestrationModeCustom),
	}, rawMode) {
		return fmt.Errorf("%w: 未知的编排模式 %q", ErrInvalid, o.Mode)
	}
	rawDrive := strings.ToLower(strings.TrimSpace(o.DriveMode))
	if rawDrive != "" && rawDrive != OrchestrationDriveAIHServer && rawDrive != OrchestrationDriveOAuth {
		return fmt.Errorf("%w: 未知的驱动模式 %q", ErrInvalid, o.DriveMode)
	}
	n := o.Normalized()
	if n.Mode != OrchestrationModeCustom {
		return nil
	}
	if err := validateOrchestrationProfile(n.Profiles.AIHServer, OrchestrationDriveAIHServer, embeddedEfforts); err != nil {
		return err
	}
	return validateOrchestrationProfile(n.Profiles.OAuth, OrchestrationDriveOAuth, embeddedEfforts)
}

func validateOrchestrationProfile(p OrchestrationProfile, driveMode string, embeddedEfforts map[string]string) error {
	p = p.Normalized(driveMode)
	prefix := fmt.Sprintf("编排配置（%s）", driveMode)
	if p.Scheduler.MaxParallelAgents < 1 || p.Scheduler.MaxParallelAgents > 16 {
		return fmt.Errorf("%w: %s：最大并行子代理数必须在 1 到 16 之间", ErrInvalid, prefix)
	}
	minOrder, minOK := orchestrationEffortOrder[p.Scheduler.MinEffort]
	if !minOK {
		return fmt.Errorf("%w: %s：无效的最低推理级别 %q", ErrInvalid, prefix, p.Scheduler.MinEffort)
	}
	maxOrder, maxOK := orchestrationEffortOrder[p.Scheduler.MaxEffort]
	if !maxOK {
		return fmt.Errorf("%w: %s：无效的最高推理级别 %q", ErrInvalid, prefix, p.Scheduler.MaxEffort)
	}
	defOrder, defOK := orchestrationEffortOrder[p.Scheduler.DefaultEffort]
	if !defOK {
		return fmt.Errorf("%w: %s：无效的默认推理级别 %q", ErrInvalid, prefix, p.Scheduler.DefaultEffort)
	}
	if minOrder > maxOrder {
		return fmt.Errorf("%w: %s：最低推理级别不能高于最高推理级别", ErrInvalid, prefix)
	}
	if defOrder < minOrder {
		return fmt.Errorf("%w: %s：默认推理级别不能低于最低推理级别", ErrInvalid, prefix)
	}
	if defOrder > maxOrder {
		return fmt.Errorf("%w: %s：默认推理级别不能高于最高推理级别", ErrInvalid, prefix)
	}
	checkEffort := func(label, effort string, allowSymbolic bool) error {
		if allowSymbolic && (effort == "skip" || effort == "on_demand") {
			return nil
		}
		order, ok := orchestrationEffortOrder[effort]
		if !ok {
			return fmt.Errorf("%w: %s：%s 无效的推理级别 %q", ErrInvalid, prefix, label, effort)
		}
		if order < minOrder {
			return fmt.Errorf("%w: %s：%s 推理级别 %q 低于最低要求 %s", ErrInvalid, prefix, label, effort, p.Scheduler.MinEffort)
		}
		if order > maxOrder {
			return fmt.Errorf("%w: %s：%s 推理级别 %q 高于最高上限 %s", ErrInvalid, prefix, label, effort, p.Scheduler.MaxEffort)
		}
		return nil
	}
	for _, role := range OrchestrationRoleIDs {
		entry := p.Agents[role]
		if !entry.Enabled {
			continue
		}
		if strings.TrimSpace(entry.Model) == "" {
			return fmt.Errorf("%w: %s：%s 已启用，必须选择模型", ErrInvalid, prefix, role)
		}
		if driveMode == OrchestrationDriveOAuth && isCrossProviderModelForOAuth(entry.Model) {
			return fmt.Errorf("%w: %s：%s 在 OAuth 直连驱动下不支持跨 Provider 模型 %q", ErrInvalid, prefix, role, entry.Model)
		}
		if _, hasEmbedded := embeddedEfforts[strings.ToLower(strings.TrimSpace(entry.Model))]; !hasEmbedded {
			if err := checkEffort(role, entry.Effort, false); err != nil {
				return err
			}
		}
	}
	if p.Scheduler.DynamicEffort {
		for _, rule := range p.DynamicEffortMatrix {
			if err := checkEffort(rule.Label+"·planner", rule.Planner, true); err != nil {
				return err
			}
			if err := checkEffort(rule.Label+"·executor", rule.Executor, true); err != nil {
				return err
			}
			if err := checkEffort(rule.Label+"·reviewer", rule.Reviewer, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// FormatOrchestrationPrompt builds a concise prompt block summarizing active
// multi-agent orchestration roles, policy flags, and dynamic effort rules.
func FormatOrchestrationPrompt(mode OrchestrationMode, driveMode string, profile OrchestrationProfile) string {
	enabled := profile.EnabledRoles()
	if len(enabled) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## 多 Agent 调度编排策略\n")
	fmt.Fprintf(&b, "编排模式：%s；驱动模式：%s；最大并行子代理：%d；速度：%s；推理范围：[%s..%s，默认 %s]。\n",
		mode, normalizeOrchestrationDriveMode(driveMode), profile.Scheduler.MaxParallelAgents,
		profile.Scheduler.Speed, profile.Scheduler.MinEffort, profile.Scheduler.MaxEffort, profile.Scheduler.DefaultEffort)
	b.WriteString("已启用角色：\n")
	for _, role := range enabled {
		entry := profile.Agents[role]
		duty := orchestrationRoleDuty[role]
		fmt.Fprintf(&b, "- %s（%s）：model=%s, effort=%s\n", role, duty, entry.Model, entry.Effort)
	}
	var flags []string
	if profile.Scheduler.SkipPlannerForSimpleTasks {
		flags = append(flags, "简单任务可跳过 Planner")
	}
	if profile.Scheduler.RequireReviewForCriticalTasks {
		flags = append(flags, "关键/并发任务必须经过独立 Reviewer 审查")
	}
	if profile.Scheduler.RequireTests {
		flags = append(flags, "必须完成实际构建/运行验证")
	}
	if len(flags) > 0 {
		b.WriteString("策略约束：" + strings.Join(flags, "；") + "。\n")
	}
	if profile.Scheduler.DynamicEffort && len(profile.DynamicEffortMatrix) > 0 {
		b.WriteString("动态推理升级矩阵：\n")
		for _, rule := range profile.DynamicEffortMatrix {
			fmt.Fprintf(&b, "- %s：planner=%s, executor=%s, reviewer=%s\n", rule.Label, rule.Planner, rule.Executor, rule.Reviewer)
		}
	}
	return b.String()
}

type actorSourceContextKey struct{}

// WithActorSource records the authenticated origin of an operator action
// (for example "webui_operator" or "management_api") on the request context.
func WithActorSource(ctx context.Context, source string) context.Context {
	trimmed := strings.TrimSpace(source)
	if ctx == nil || trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, actorSourceContextKey{}, trimmed)
}

// ActorSourceFromContext returns the origin attached by WithActorSource.
func ActorSourceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(actorSourceContextKey{}).(string)
	return strings.TrimSpace(value)
}

func approvedReviewRunID(item Requirement) string {
	if item.Workflow == nil {
		return ""
	}
	for i := len(item.StageRuns) - 1; i >= 0; i-- {
		r := item.StageRuns[i]
		if r.Stage == "review" && r.Status == "completed" && r.Verdict == "approve" && r.Revision == item.ExecutionRevision {
			return r.ID
		}
	}
	return ""
}

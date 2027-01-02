package requirements

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// OrchestrationMode controls how the requirements scheduler coordinates agents.
type OrchestrationMode string

const (
	OrchestrationModeSingle OrchestrationMode = "single"
	OrchestrationModeCustom OrchestrationMode = "custom"
)

// OrchestrationRoleIDs lists the 8 standard multi-agent roles in fixed order.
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

// OrchestrationRoleMeta describes display and default prompt metadata for a role.
type OrchestrationRoleMeta struct {
	ID                  string `json:"id"`
	Label               string `json:"label"`
	Title               string `json:"title"`
	Duty                string `json:"duty"`
	IsPrimary           bool   `json:"isPrimary,omitempty"`
	DefaultDescription  string `json:"defaultDescription"`
	DefaultInstructions string `json:"defaultInstructions"`
}

// OrchestrationModelOption describes one routable model candidate in the
// provider-agnostic orchestration catalog.
type OrchestrationModelOption struct {
	ID               string   `json:"id"`
	Providers        []string `json:"providers"`
	Routable         bool     `json:"routable"`
	IsAlias          bool     `json:"isAlias,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts"`
	EffortDeclared   bool     `json:"effortDeclared"`
	EmbeddedEffort   string   `json:"embeddedEffort,omitempty"`
}

// OrchestrationCatalog lists all routable models and canonical effort levels
// available to the requirements multi-agent scheduler.
type OrchestrationCatalog struct {
	Models     []OrchestrationModelOption `json:"models"`
	AllEfforts []string                   `json:"allEfforts"`
}

// EmbeddedEffortMap returns catalog-confirmed embedded effort mappings
// (lowercase model ID -> reasoning effort).
func (c OrchestrationCatalog) EmbeddedEffortMap() map[string]string {
	out := make(map[string]string)
	for _, opt := range c.Models {
		if opt.EmbeddedEffort == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(opt.ID))
		if key != "" {
			out[key] = opt.EmbeddedEffort
		}
	}
	return out
}

// OrchestrationPresets bundles built-in role metadata and starter templates.
type OrchestrationPresets struct {
	Recommended OrchestrationProfile    `json:"recommended"`
	Default     OrchestrationProfile    `json:"default"`
	Roles       []OrchestrationRoleMeta `json:"roles"`
}

var orchestrationRoleCatalog = []OrchestrationRoleMeta{
	{
		ID:                  "orchestrator",
		Label:               "Orchestrator",
		Title:               "主控调度",
		Duty:                "主控、任务调度",
		IsPrimary:           true,
		DefaultDescription:  "Primary orchestrator coordinating task decomposition, effort escalation, and subagent delegation.",
		DefaultInstructions: "Decompose tasks cleanly, delegate parallel read-only exploration and focused implementation to specialized subagents, and require independent verification for critical changes.",
	},
	{
		ID:                  "planner",
		Label:               "Planner",
		Title:               "架构规划",
		Duty:                "架构设计、技术决策",
		DefaultDescription:  "Architecture design, interface boundaries, technical decision records, and multi-module execution planning.",
		DefaultInstructions: "Produce concise, boundary-preserving architecture plans with clear invariants, failure modes, and verification criteria.",
	},
	{
		ID:                  "backend",
		Label:               "Backend",
		Title:               "核心后端",
		Duty:                "核心后端、并发限流",
		DefaultDescription:  "Core backend services, concurrency control, rate limiting, data consistency, and fault tolerance.",
		DefaultInstructions: "Focus on correctness, lock ordering, transaction boundaries, idempotency, and graceful error handling.",
	},
	{
		ID:                  "executor",
		Label:               "Executor",
		Title:               "常规开发",
		Duty:                "常规业务开发",
		DefaultDescription:  "Focused feature implementation, business logic delivery, and incremental code changes.",
		DefaultInstructions: "Implement scoped changes cleanly while keeping modules cohesive and preserving existing behavior.",
	},
	{
		ID:                  "frontend",
		Label:               "Frontend",
		Title:               "前端 UI/UX",
		Duty:                "前端开发、UI/UX",
		DefaultDescription:  "Frontend components, interactive workflows, state management, accessibility, and visual layout.",
		DefaultInstructions: "Build accessible, responsive UI components that follow the repository visual guidelines without unnecessary visual clutter.",
	},
	{
		ID:                  "reviewer",
		Label:               "Reviewer",
		Title:               "独立审查",
		Duty:                "独立审查、风险分析",
		DefaultDescription:  "Independent code review, concurrency/security risk analysis, invariant checks, and regression detection.",
		DefaultInstructions: "Review diffs critically for regressions, edge cases, race conditions, and requirement gaps before approving.",
	},
	{
		ID:                  "tester",
		Label:               "Tester",
		Title:               "测试验证",
		Duty:                "真实运行验收、压测",
		DefaultDescription:  "End-to-end verification, real runtime checks, load/stress validation, and edge-case reproduction.",
		DefaultInstructions: "Verify real builds, live API behavior, and browser interactions; report exact commands and observed evidence.",
	},
	{
		ID:                  "explorer",
		Label:               "Explorer",
		Title:               "代码探索",
		Duty:                "代码探索、调用链分析",
		DefaultDescription:  "Fast read-only codebase exploration, symbol lookup, call-chain tracing, and dependency mapping.",
		DefaultInstructions: "Trace symbol references and architectural boundaries rapidly without modifying workspace files.",
	},
}

var orchestrationRoleDuty = map[string]string{
	"orchestrator": "主控、任务调度",
	"planner":      "架构设计、技术决策",
	"backend":      "核心后端、并发限流",
	"executor":     "常规业务开发",
	"frontend":     "前端开发、UI/UX",
	"reviewer":     "独立审查、风险分析",
	"tester":       "真实运行验收、压测",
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

// OrchestrationRoleCatalog returns a copy of the canonical 8-role metadata list.
func OrchestrationRoleCatalog() []OrchestrationRoleMeta {
	return append([]OrchestrationRoleMeta(nil), orchestrationRoleCatalog...)
}

// OrchestrationAgentEntry configures one specialized role in the scheduler.
type OrchestrationAgentEntry struct {
	Enabled      bool   `json:"enabled"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Description  string `json:"description,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// OrchestrationSchedulerPolicy defines effort bounds, concurrency, and review/test gates.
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

// OrchestrationDynamicEffortRule maps task complexity to role effort overrides.
type OrchestrationDynamicEffortRule struct {
	Complexity string `json:"complexity"`
	Label      string `json:"label"`
	Planner    string `json:"planner"`
	Executor   string `json:"executor"`
	Reviewer   string `json:"reviewer"`
}

// OrchestrationProfile holds the complete provider-agnostic multi-agent plan.
type OrchestrationProfile struct {
	Agents              map[string]OrchestrationAgentEntry `json:"agents"`
	Scheduler           OrchestrationSchedulerPolicy       `json:"scheduler"`
	DynamicEffortMatrix []OrchestrationDynamicEffortRule   `json:"dynamicEffortMatrix"`
}

// SchedulerOrchestration defines multi-agent orchestration settings attached to
// the requirements scheduler. It is intentionally provider-agnostic.
type SchedulerOrchestration struct {
	Mode    OrchestrationMode    `json:"mode"`
	Profile OrchestrationProfile `json:"profile"`
}

// UnmarshalJSON accepts the canonical {mode, profile} shape and transparently
// migrates legacy persisted records that stored {mode, driveMode, profiles}.
func (o *SchedulerOrchestration) UnmarshalJSON(data []byte) error {
	var raw struct {
		Mode      OrchestrationMode     `json:"mode"`
		Profile   *OrchestrationProfile `json:"profile"`
		DriveMode string                `json:"driveMode"`
		Profiles  *struct {
			AIHServer *OrchestrationProfile `json:"aih_server"`
			OAuth     *OrchestrationProfile `json:"oauth"`
		} `json:"profiles"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	o.Mode = raw.Mode
	switch {
	case raw.Profile != nil:
		o.Profile = *raw.Profile
	case raw.Profiles != nil && strings.EqualFold(strings.TrimSpace(raw.DriveMode), "oauth") && raw.Profiles.OAuth != nil:
		o.Profile = *raw.Profiles.OAuth
	case raw.Profiles != nil && raw.Profiles.AIHServer != nil:
		o.Profile = *raw.Profiles.AIHServer
	case raw.Profiles != nil && raw.Profiles.OAuth != nil:
		o.Profile = *raw.Profiles.OAuth
	default:
		o.Profile = OrchestrationProfile{}
	}
	return nil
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
	for _, meta := range orchestrationRoleCatalog {
		if meta.ID == role {
			return meta.DefaultDescription
		}
	}
	return ""
}

// RecommendedOrchestrationProfile returns the recommended 8-agent orchestration preset.
func RecommendedOrchestrationProfile() OrchestrationProfile {
	agents := map[string]OrchestrationAgentEntry{
		"orchestrator": {Enabled: true, Model: "gpt-6.2-sol", Effort: "medium"},
		"planner":      {Enabled: true, Model: "gemini-4-neon", Effort: "high"},
		"backend":      {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
		"executor":     {Enabled: true, Model: "gemini-helium", Effort: "high"},
		"frontend":     {Enabled: true, Model: "gemini-4-neon", Effort: "high"},
		"reviewer":     {Enabled: true, Model: "gpt-6.2-sol", Effort: "high"},
		"tester":       {Enabled: true, Model: "gemini-helium", Effort: "medium"},
		"explorer":     {Enabled: true, Model: "gemini-helium", Effort: "medium"},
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

// DefaultOrchestrationProfile returns a profile with all 8 role toggles disabled.
func DefaultOrchestrationProfile() OrchestrationProfile {
	profile := RecommendedOrchestrationProfile()
	for _, role := range OrchestrationRoleIDs {
		entry := profile.Agents[role]
		entry.Enabled = false
		profile.Agents[role] = entry
	}
	return profile
}

// BuildOrchestrationPresets returns built-in templates and role definitions.
func BuildOrchestrationPresets() OrchestrationPresets {
	return OrchestrationPresets{
		Recommended: RecommendedOrchestrationProfile(),
		Default:     DefaultOrchestrationProfile(),
		Roles:       OrchestrationRoleCatalog(),
	}
}

// DefaultSchedulerOrchestration returns the default orchestration configuration (single mode).
func DefaultSchedulerOrchestration() *SchedulerOrchestration {
	return &SchedulerOrchestration{
		Mode:    OrchestrationModeSingle,
		Profile: DefaultOrchestrationProfile(),
	}
}

func normalizeOrchestrationMode(raw OrchestrationMode) OrchestrationMode {
	if strings.EqualFold(strings.TrimSpace(string(raw)), string(OrchestrationModeCustom)) {
		return OrchestrationModeCustom
	}
	return OrchestrationModeSingle
}

// Normalized returns a normalized deep copy of the orchestration configuration.
func (o *SchedulerOrchestration) Normalized() *SchedulerOrchestration {
	if o == nil {
		return nil
	}
	return &SchedulerOrchestration{
		Mode:    normalizeOrchestrationMode(o.Mode),
		Profile: o.Profile.Normalized(),
	}
}

// Normalized fills missing roles, policy fields, and dynamic effort matrix rows.
func (p OrchestrationProfile) Normalized() OrchestrationProfile {
	base := DefaultOrchestrationProfile()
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

// ActiveProfile returns the normalized profile.
func (o *SchedulerOrchestration) ActiveProfile() OrchestrationProfile {
	if o == nil {
		return DefaultOrchestrationProfile()
	}
	return o.Profile.Normalized()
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

// Validate validates orchestration settings. Only custom mode enforces full
// role and dynamic-effort bounds so single mode stays lightweight.
func (o *SchedulerOrchestration) Validate(embeddedEfforts map[string]string) error {
	if o == nil {
		return nil
	}
	rawMode := strings.ToLower(strings.TrimSpace(string(o.Mode)))
	if rawMode != "" && !slices.Contains([]string{
		string(OrchestrationModeSingle),
		string(OrchestrationModeCustom),
	}, rawMode) {
		return fmt.Errorf("%w: 未知的编排模式 %q", ErrInvalid, o.Mode)
	}
	n := o.Normalized()
	if n.Mode != OrchestrationModeCustom {
		return nil
	}
	return validateOrchestrationProfile(n.Profile, embeddedEfforts)
}

func validateOrchestrationProfile(p OrchestrationProfile, embeddedEfforts map[string]string) error {
	p = p.Normalized()
	const prefix = "多 Agent 编排配置"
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

// FormatOrchestrationPrompt builds a concise, provider-agnostic prompt block
// summarizing active multi-agent orchestration roles, policy flags, and dynamic effort rules.
func FormatOrchestrationPrompt(mode OrchestrationMode, profile OrchestrationProfile) string {
	enabled := profile.EnabledRoles()
	if len(enabled) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## 多 Agent 调度编排策略\n")
	fmt.Fprintf(&b, "编排模式：%s；最大并行子代理：%d；速度：%s；推理范围：[%s..%s，默认 %s]。\n",
		mode, profile.Scheduler.MaxParallelAgents,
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

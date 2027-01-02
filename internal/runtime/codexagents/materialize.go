package codexagents

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// MaterializedRole 描述单个已物化到磁盘的子代理角色 TOML。
type MaterializedRole struct {
	Role        RoleID `json:"role"`
	Description string `json:"description"`
	ConfigFile  string `json:"configFile"`
	TOML        string `json:"toml"`
}

// MaterializedResult 包含物化后的目录、角色文件、主控参数和调度指令。
type MaterializedResult struct {
	Resolution            Resolution         `json:"resolution"`
	RoleDir               string             `json:"roleDir"`
	Orchestrator          *AgentEntry        `json:"orchestrator,omitempty"`
	Subagents             []MaterializedRole `json:"subagents"`
	DeveloperInstructions string             `json:"developerInstructions,omitempty"`
	Speed                 SpeedMode          `json:"speed"`
	MaxParallelAgents     int                `json:"maxParallelAgents"`
}

// PreviewOutput 为 WebUI 实时展示生成的 Codex 原生 TOML 与 Harness YAML。
type PreviewOutput struct {
	TOML string `json:"toml"`
	YAML string `json:"yaml"`
}

var safeRefPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// DriveModeForBaseURL 根据上游地址是否指向本机 AIH Gateway 判断驱动模式。
func DriveModeForBaseURL(rawBaseURL string) DriveMode {
	trimmed := strings.TrimSpace(rawBaseURL)
	if trimmed == "" {
		return DriveModeOAuth
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return DriveModeOAuth
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "0.0.0.0" {
		return DriveModeAIHServer
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return DriveModeAIHServer
	}
	return DriveModeOAuth
}

// ResolveAndMaterialize 解析指定账号与驱动模式的生效配置，并在激活时物化角色 TOML。
func ResolveAndMaterialize(ctx context.Context, aiHomeDir, accountRef string, mode DriveMode) (MaterializedResult, error) {
	if strings.TrimSpace(aiHomeDir) == "" {
		return MaterializedResult{}, nil
	}
	store, err := NewStore(aiHomeDir)
	if err != nil {
		return MaterializedResult{}, err
	}
	resolution, err := store.Resolve(ctx, accountRef, mode)
	if err != nil {
		return MaterializedResult{}, err
	}
	if !resolution.Active {
		return MaterializedResult{Resolution: resolution}, nil
	}
	return Materialize(aiHomeDir, resolution)
}

// ResolveCLIArgs 解析并物化配置，并结合 existingArgs 过滤已显式指定的参数后返回 -c 参数列表。
func ResolveCLIArgs(ctx context.Context, aiHomeDir, accountRef string, mode DriveMode, existingArgs []string) ([]string, error) {
	mat, err := ResolveAndMaterialize(ctx, aiHomeDir, accountRef, mode)
	if err != nil {
		return nil, err
	}
	return BuildCLIArgs(existingArgs, mat), nil
}

// InsertSubcommandArgs 把 -c 参数放到非受限位置：对于 exec/resume/fork/review/app-server
// 插在子命令之后，其它入口放在参数列表前部。
func InsertSubcommandArgs(args []string, extra []string) []string {
	if len(extra) == 0 {
		return args
	}
	if len(args) > 0 {
		first := strings.TrimSpace(args[0])
		switch first {
		case "exec", "resume", "fork", "review", "app-server":
			next := make([]string, 0, len(args)+len(extra))
			next = append(next, args[0])
			next = append(next, extra...)
			next = append(next, args[1:]...)
			return next
		}
	}
	next := make([]string, 0, len(extra)+len(args))
	next = append(next, extra...)
	next = append(next, args...)
	return next
}

// Materialize 将生效的 Agents 配置物化到 AIHomeDir 下的独立角色 TOML 目录。
// 注意：刻意不写到 $CODEX_HOME/agents/，避免 Codex 0.179+ 自动扫描产生重复或缺 name 告警。
func Materialize(aiHomeDir string, resolution Resolution) (MaterializedResult, error) {
	roleDir := RoleDirectory(strings.TrimSpace(aiHomeDir), resolution)
	return materializeToDir(roleDir, resolution)
}

// MaterializeCustom writes a custom orchestration profile (for example from the
// requirements scheduler) into an isolated namespace under run/codex-agents/<namespace>/<driveMode>/
// without touching global/account Codex Agents directories or $CODEX_HOME/agents/.
func MaterializeCustom(aiHomeDir, namespace string, mode DriveMode, profile Profile) (MaterializedResult, error) {
	if mode != DriveModeOAuth {
		mode = DriveModeAIHServer
	}
	normalized := profile.Normalize(mode)
	enabled := normalized.EnabledRoleIDs()
	resolution := Resolution{
		DriveMode:    mode,
		Source:       SourceGlobal,
		AccountMode:  OverrideInherit,
		Active:       len(enabled) > 0,
		EnabledRoles: enabled,
		Effective:    normalized,
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" || !safeRefPattern.MatchString(ns) {
		ns = "custom"
	}
	roleDir := ""
	if root := strings.TrimSpace(aiHomeDir); root != "" {
		roleDir = filepath.Join(root, "run", "codex-agents", ns, string(mode))
	}
	return materializeToDir(roleDir, resolution)
}

func materializeToDir(roleDir string, resolution Resolution) (MaterializedResult, error) {
	result := MaterializedResult{
		Resolution:        resolution,
		Speed:             resolution.Effective.Scheduler.Speed,
		MaxParallelAgents: resolution.Effective.Scheduler.MaxParallelAgents,
	}
	if !resolution.Active {
		return result, nil
	}
	if roleDir != "" {
		if err := os.MkdirAll(roleDir, 0o700); err != nil {
			return MaterializedResult{}, fmt.Errorf("创建 Codex Agents 配置目录失败: %w", err)
		}
		result.RoleDir = roleDir
	}

	eff := resolution.Effective
	if orch, ok := eff.Agents[RoleOrchestrator]; ok && orch.Enabled {
		copyOrch := orch
		result.Orchestrator = &copyOrch
	}

	enabledSubagents := make(map[RoleID]bool, len(subagentRoles))
	for _, role := range subagentRoles {
		entry := eff.Agents[role]
		if !entry.Enabled {
			continue
		}
		enabledSubagents[role] = true
		meta, _ := LookupRoleMeta(role)
		desc := strings.TrimSpace(entry.Description)
		if desc == "" {
			desc = meta.DefaultDescription
		}
		roleTOML := renderRoleTOML(role, entry, eff.Scheduler)
		configPath := ""
		if result.RoleDir != "" {
			configPath = filepath.Join(result.RoleDir, string(role)+".toml")
			if err := writeAtomicPrivateFile(configPath, []byte(roleTOML)); err != nil {
				return MaterializedResult{}, fmt.Errorf("写入 Codex Agent 角色配置 %s 失败: %w", role, err)
			}
		}
		result.Subagents = append(result.Subagents, MaterializedRole{
			Role:        role,
			Description: desc,
			ConfigFile:  configPath,
			TOML:        roleTOML,
		})
	}

	if result.RoleDir != "" {
		cleanupUnusedRoleFiles(result.RoleDir, enabledSubagents)
	}
	result.DeveloperInstructions = buildOrchestratorInstructions(eff, result.Orchestrator != nil, len(result.Subagents) > 0)
	return result, nil
}

// RoleDirectory 返回全局或账号级已物化子代理 TOML 角色目录路径。
func RoleDirectory(aiHomeDir string, resolution Resolution) string {
	root := strings.TrimSpace(aiHomeDir)
	if root == "" {
		return ""
	}
	drive := string(resolution.DriveMode)
	if drive == "" {
		drive = string(DriveModeAIHServer)
	}
	if resolution.Source == SourceAccount && resolution.AccountRef != "" && safeRefPattern.MatchString(resolution.AccountRef) {
		return filepath.Join(root, "run", "codex-agents", "accounts", resolution.AccountRef, drive)
	}
	return filepath.Join(root, "run", "codex-agents", "global", drive)
}

func cleanupUnusedRoleFiles(dir string, keep map[RoleID]bool) {
	for _, role := range subagentRoles {
		if keep[role] {
			continue
		}
		_ = os.Remove(filepath.Join(dir, string(role)+".toml"))
	}
}

func renderRoleTOML(role RoleID, entry AgentEntry, sched SchedulerConfig) string {
	meta, _ := LookupRoleMeta(role)
	var b strings.Builder
	b.WriteString("# Managed by AI Home (Codex Agents)\n")
	b.WriteString("model = " + strconv.Quote(entry.Model) + "\n")
	b.WriteString("model_reasoning_effort = " + strconv.Quote(entry.Effort) + "\n")
	if sched.Speed == SpeedFast && !IsCrossProviderModelForOAuth(entry.Model) {
		b.WriteString("service_tier = \"fast\"\n")
	}
	instructions := strings.TrimSpace(entry.Instructions)
	if instructions == "" {
		instructions = meta.DefaultInstructions
	}
	if sched.RequireReviewForCriticalTasks && (role == RoleBackend || role == RoleExecutor || role == RoleReviewer) {
		instructions += "\nConstraint: concurrency, rate-limiting, locking, and state-consistency changes must pass independent Reviewer verification."
	}
	b.WriteString("developer_instructions = " + strconv.Quote(instructions) + "\n")
	return b.String()
}

func buildOrchestratorInstructions(profile Profile, orchestratorEnabled, hasSubagents bool) string {
	if !orchestratorEnabled && !hasSubagents {
		return ""
	}
	var lines []string
	if orchestratorEnabled {
		orch := profile.Agents[RoleOrchestrator]
		if custom := strings.TrimSpace(orch.Instructions); custom != "" {
			lines = append(lines, custom)
		} else if meta, ok := LookupRoleMeta(RoleOrchestrator); ok {
			lines = append(lines, meta.DefaultInstructions)
		}
	}
	var activeSubagents []string
	for _, role := range subagentRoles {
		entry := profile.Agents[role]
		if !entry.Enabled {
			continue
		}
		meta, _ := LookupRoleMeta(role)
		activeSubagents = append(activeSubagents, fmt.Sprintf("%s (%s/%s: %s)", role, entry.Model, entry.Effort, meta.Duty))
	}
	if len(activeSubagents) > 0 {
		lines = append(lines, "Active managed agents: "+strings.Join(activeSubagents, "; ")+".")
	}
	sched := profile.Scheduler
	var policyFlags []string
	policyFlags = append(policyFlags,
		fmt.Sprintf("effort=[%s..%s, default=%s]", sched.MinEffort, sched.MaxEffort, sched.DefaultEffort),
		fmt.Sprintf("max_parallel=%d", sched.MaxParallelAgents),
		fmt.Sprintf("speed=%s", sched.Speed),
	)
	if sched.SkipPlannerForSimpleTasks {
		policyFlags = append(policyFlags, "skip_planner_for_simple_tasks=true")
	}
	if sched.RequireReviewForCriticalTasks {
		policyFlags = append(policyFlags, "require_reviewer_for_critical_or_concurrency_tasks=true")
	}
	if sched.RequireTests {
		policyFlags = append(policyFlags, "require_tests=true")
	}
	lines = append(lines, "Scheduler policy: "+strings.Join(policyFlags, ", ")+".")

	if sched.DynamicEffort && len(profile.DynamicEffortMatrix) > 0 {
		var rules []string
		for _, rule := range profile.DynamicEffortMatrix {
			rules = append(rules, fmt.Sprintf("%s=>planner:%s,executor:%s,reviewer:%s", rule.Complexity, rule.Planner, rule.Executor, rule.Reviewer))
		}
		lines = append(lines, "Dynamic effort escalation: "+strings.Join(rules, " | ")+".")
	}
	return strings.Join(lines, "\n")
}

// BuildCLIArgs 把物化后的配置转换为 Codex CLI `-c key=value` 参数，
// 并自动尊重用户在 existingArgs 里显式传入的覆盖值（-m/-c 等）。
func BuildCLIArgs(existingArgs []string, mat MaterializedResult) []string {
	if !mat.Resolution.Active {
		return nil
	}
	explicit := scanExplicitOverrides(existingArgs)
	var args []string
	appendConfig := func(key, tomlValue string) {
		if explicit[key] {
			return
		}
		args = append(args, "-c", key+"="+tomlValue)
	}

	if mat.Orchestrator != nil {
		if !explicit["model"] && !explicit["--model-flag"] && mat.Orchestrator.Model != "" {
			appendConfig("model", strconv.Quote(mat.Orchestrator.Model))
		}
		if mat.Orchestrator.Effort != "" {
			appendConfig("model_reasoning_effort", strconv.Quote(mat.Orchestrator.Effort))
		}
		tier := "default"
		if mat.Speed == SpeedFast {
			tier = "fast"
		}
		appendConfig("service_tier", strconv.Quote(tier))
	}

	if len(mat.Subagents) > 0 && !explicit["--no-subagents"] {
		appendConfig("agents.enabled", "true")
		if mat.MaxParallelAgents > 0 {
			appendConfig("agents.max_concurrent_threads_per_session", strconv.Itoa(mat.MaxParallelAgents))
		}
		for _, sub := range mat.Subagents {
			prefix := "agents." + string(sub.Role) + "."
			appendConfig(prefix+"description", strconv.Quote(sub.Description))
			if sub.ConfigFile != "" {
				appendConfig(prefix+"config_file", strconv.Quote(sub.ConfigFile))
			}
		}
	}

	if mat.DeveloperInstructions != "" {
		appendConfig("developer_instructions", strconv.Quote(mat.DeveloperInstructions))
	}
	return args
}

func scanExplicitOverrides(args []string) map[string]bool {
	explicit := make(map[string]bool)
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "--" {
			break
		}
		switch {
		case arg == "-m" || arg == "--model" || strings.HasPrefix(arg, "--model="):
			explicit["--model-flag"] = true
		case arg == "--no-subagents":
			explicit["--no-subagents"] = true
		case arg == "-c" || arg == "--config":
			if i+1 < len(args) {
				recordConfigKey(explicit, args[i+1])
				i++
			}
		case strings.HasPrefix(arg, "--config="):
			recordConfigKey(explicit, strings.TrimPrefix(arg, "--config="))
		case strings.HasPrefix(arg, "-c") && len(arg) > 2:
			recordConfigKey(explicit, strings.TrimPrefix(arg, "-c"))
		}
	}
	return explicit
}

func recordConfigKey(explicit map[string]bool, expr string) {
	key, _, found := strings.Cut(expr, "=")
	if !found {
		return
	}
	normalized := strings.TrimSpace(key)
	if normalized != "" {
		explicit[normalized] = true
	}
}

// ApplyDesktopTOML 将生效的 Agents 配置写入 Codex Desktop 隔离 config.toml。
// 当未激活任何 Agent 时原样返回，保持 Codex Harness 默认行为。
func ApplyDesktopTOML(configTOML string, mat MaterializedResult) string {
	if !mat.Resolution.Active {
		return configTOML
	}
	// 先移除宿主里可能存在的 [agents] 与受管子代理表，避免重复定义。
	cleaned := stripCodexAgentsSections(configTOML)
	var rootLines []string
	if mat.Orchestrator != nil {
		cleaned = stripRootKeys(cleaned, map[string]bool{
			"model":                  true,
			"model_reasoning_effort": true,
			"service_tier":           true,
		})
		if mat.Orchestrator.Model != "" {
			rootLines = append(rootLines, "model = "+strconv.Quote(mat.Orchestrator.Model))
		}
		if mat.Orchestrator.Effort != "" {
			rootLines = append(rootLines, "model_reasoning_effort = "+strconv.Quote(mat.Orchestrator.Effort))
		}
		tier := "default"
		if mat.Speed == SpeedFast {
			tier = "fast"
		}
		rootLines = append(rootLines, "service_tier = "+strconv.Quote(tier))
	}
	if mat.DeveloperInstructions != "" {
		cleaned = stripRootKeys(cleaned, map[string]bool{"developer_instructions": true})
		rootLines = append(rootLines, "developer_instructions = "+strconv.Quote(mat.DeveloperInstructions))
	}

	var out strings.Builder
	for _, line := range rootLines {
		out.WriteString(line)
		out.WriteByte('\n')
	}
	trimmedBody := strings.TrimSpace(cleaned)
	if trimmedBody != "" {
		out.WriteString(trimmedBody)
		out.WriteByte('\n')
	}
	if len(mat.Subagents) > 0 {
		out.WriteString("\n[agents]\n")
		out.WriteString("enabled = true\n")
		if mat.MaxParallelAgents > 0 {
			out.WriteString("max_concurrent_threads_per_session = " + strconv.Itoa(mat.MaxParallelAgents) + "\n")
		}
		for _, sub := range mat.Subagents {
			out.WriteString("\n[agents." + string(sub.Role) + "]\n")
			out.WriteString("description = " + strconv.Quote(sub.Description) + "\n")
			if sub.ConfigFile != "" {
				out.WriteString("config_file = " + strconv.Quote(sub.ConfigFile) + "\n")
			}
		}
	}
	return out.String()
}

func stripCodexAgentsSections(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	skipSection := false
	inRoot := true
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inRoot = false
			lower := strings.ToLower(trimmed)
			skipSection = lower == "[agents]" || strings.HasPrefix(lower, "[agents.")
			if skipSection {
				continue
			}
		}
		if skipSection {
			continue
		}
		if inRoot {
			if key, _, ok := strings.Cut(trimmed, "="); ok {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), "agents.") {
					continue
				}
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func stripRootKeys(content string, keys map[string]bool) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	inRoot := true
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inRoot = false
		}
		if inRoot {
			if key, _, ok := strings.Cut(trimmed, "="); ok {
				if keys[strings.ToLower(strings.TrimSpace(key))] {
					continue
				}
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// RenderPreview 生成 WebUI 展示用的 Codex 原生 TOML 片段与 Harness YAML 策略。
func RenderPreview(profile Profile, mode DriveMode, roleDir string, embeddedEfforts map[string]string) PreviewOutput {
	p := profile.Normalize(mode)
	if roleDir == "" {
		roleDir = "~/.ai_home/run/codex-agents/global/" + string(mode)
	}
	isEmbedded := func(model string) bool {
		return len(embeddedEfforts) > 0 && embeddedEfforts[strings.ToLower(strings.TrimSpace(model))] != ""
	}

	var tomlBuf strings.Builder
	enabled := p.EnabledRoleIDs()
	if len(enabled) == 0 {
		tomlBuf.WriteString("# 所有 Agent 开关当前均为关闭状态：将完全使用 Codex Harness 默认调度，不注入任何覆盖配置。\n")
	} else {
		orch := p.Agents[RoleOrchestrator]
		if orch.Enabled {
			tomlBuf.WriteString("# Orchestrator（主控会话）\n")
			tomlBuf.WriteString("model = " + strconv.Quote(orch.Model) + "\n")
			tomlBuf.WriteString("model_reasoning_effort = " + strconv.Quote(orch.Effort) + "\n")
			tier := "default"
			if p.Scheduler.Speed == SpeedFast {
				tier = "fast"
			}
			tomlBuf.WriteString("service_tier = " + strconv.Quote(tier) + "\n")
		}
		hasSubagent := false
		for _, role := range subagentRoles {
			if p.Agents[role].Enabled {
				hasSubagent = true
				break
			}
		}
		if hasSubagent {
			if tomlBuf.Len() > 0 {
				tomlBuf.WriteByte('\n')
			}
			tomlBuf.WriteString("[agents]\n")
			tomlBuf.WriteString("enabled = true\n")
			tomlBuf.WriteString("max_concurrent_threads_per_session = " + strconv.Itoa(p.Scheduler.MaxParallelAgents) + "\n")
			for _, role := range subagentRoles {
				entry := p.Agents[role]
				if !entry.Enabled {
					continue
				}
				meta, _ := LookupRoleMeta(role)
				desc := strings.TrimSpace(entry.Description)
				if desc == "" {
					desc = meta.DefaultDescription
				}
				cfgPath := filepath.Join(roleDir, string(role)+".toml")
				tomlBuf.WriteString("\n[agents." + string(role) + "]\n")
				tomlBuf.WriteString("description = " + strconv.Quote(desc) + "\n")
				tomlBuf.WriteString("config_file = " + strconv.Quote(cfgPath) + "\n")
				if isEmbedded(entry.Model) {
					tomlBuf.WriteString("# -> model = " + strconv.Quote(entry.Model) + ", model_reasoning_effort = " + strconv.Quote(entry.Effort) + " (模型自带)\n")
				} else {
					tomlBuf.WriteString("# -> model = " + strconv.Quote(entry.Model) + ", model_reasoning_effort = " + strconv.Quote(entry.Effort) + "\n")
				}
			}
		}
	}

	var yamlBuf strings.Builder
	orch := p.Agents[RoleOrchestrator]
	yamlBuf.WriteString("# Drive Mode: " + string(mode) + "\n")
	if orch.Enabled {
		yamlBuf.WriteString("orchestrator:\n")
		yamlBuf.WriteString("  enabled: true\n")
		yamlBuf.WriteString("  model: " + orch.Model + "\n")
		if isEmbedded(orch.Model) {
			yamlBuf.WriteString("  effort: " + orch.Effort + " # 模型自带\n\n")
		} else {
			yamlBuf.WriteString("  effort: " + orch.Effort + "\n\n")
		}
	} else {
		yamlBuf.WriteString("orchestrator:\n  enabled: false # Codex Harness 默认\n\n")
	}
	yamlBuf.WriteString("agents:\n")
	for _, role := range subagentRoles {
		entry := p.Agents[role]
		yamlBuf.WriteString("  " + string(role) + ":\n")
		if !entry.Enabled {
			yamlBuf.WriteString("    enabled: false # Codex Harness 默认\n")
			continue
		}
		yamlBuf.WriteString("    enabled: true\n")
		yamlBuf.WriteString("    model: " + entry.Model + "\n")
		if isEmbedded(entry.Model) {
			yamlBuf.WriteString("    effort: " + entry.Effort + " # 模型自带\n")
		} else {
			yamlBuf.WriteString("    effort: " + entry.Effort + "\n")
		}
	}
	yamlBuf.WriteString("\nscheduler:\n")
	yamlBuf.WriteString("  min_effort: " + p.Scheduler.MinEffort + "\n")
	yamlBuf.WriteString("  max_effort: " + p.Scheduler.MaxEffort + "\n")
	yamlBuf.WriteString("  default_effort: " + p.Scheduler.DefaultEffort + "\n")
	yamlBuf.WriteString("  max_parallel_agents: " + strconv.Itoa(p.Scheduler.MaxParallelAgents) + "\n")
	yamlBuf.WriteString("  dynamic_effort: " + strconv.FormatBool(p.Scheduler.DynamicEffort) + "\n")
	yamlBuf.WriteString("  skip_planner_for_simple_tasks: " + strconv.FormatBool(p.Scheduler.SkipPlannerForSimpleTasks) + "\n")
	yamlBuf.WriteString("  require_review_for_critical_tasks: " + strconv.FormatBool(p.Scheduler.RequireReviewForCriticalTasks) + "\n")
	yamlBuf.WriteString("  require_tests: " + strconv.FormatBool(p.Scheduler.RequireTests) + "\n")
	yamlBuf.WriteString("  speed: " + string(p.Scheduler.Speed) + "\n")

	return PreviewOutput{
		TOML: strings.TrimRight(tomlBuf.String(), "\n"),
		YAML: strings.TrimRight(yamlBuf.String(), "\n"),
	}
}

func writeAtomicPrivateFile(path string, content []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".codex-agent-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

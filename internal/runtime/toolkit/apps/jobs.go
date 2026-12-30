package apps

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/hostexec"
	"github.com/madou1217/ai_home/internal/runtime/appinstall"

	"github.com/madou1217/ai_home/internal/runtime/providercliupgrade"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
	"github.com/madou1217/ai_home/internal/runtime/updateproxy"
	"github.com/madou1217/ai_home/internal/wintext"
)

const (
	defaultPlanExecTimeout = 5 * time.Minute
	// defaultAutoEgressAttempts 是自动代理在作业路径上最多尝试的出口数。
	defaultAutoEgressAttempts = 4
	minVerifyRetries          = 1
	maxVerifyRetries          = 12
	maxVerifyDelay            = 5 * time.Second
)

type appJobEntry struct {
	job JobView
	// release 保留任务期代理租约；作业进入终态或取消后立即释放。
	release func()
}

// JobManager 管理 CLI / Desktop / IDE 的安装、更新与卸载异步作业及 SSE 订阅。
type JobManager struct {
	manager          *Manager
	baseOpts         Options
	verifyRetries    int
	verifyRetryDelay time.Duration

	mu             sync.Mutex
	jobs           map[string]*appJobEntry
	activeByTarget map[string]string
	activeByLock   map[string]string
	watchers       map[string]map[chan JobEvent]struct{}
	allWatchers    map[chan JobEvent]struct{}
	onJobChanged   func(JobView)
}

// NewJobManager 创建应用安装生命周期作业管理器。
func NewJobManager(manager *Manager, baseOpts Options) *JobManager {
	if manager == nil {
		manager = NewManager()
	}
	retries := baseOpts.VerifyRetries
	delay := baseOpts.VerifyRetryDelay
	if retries <= 0 {
		retries = defaultVerifyRetries
		if delay <= 0 {
			delay = defaultVerifyDelay
		}
	}
	if retries < minVerifyRetries {
		retries = minVerifyRetries
	} else if retries > maxVerifyRetries {
		retries = maxVerifyRetries
	}
	if delay < 0 {
		delay = 0
	} else if delay > maxVerifyDelay {
		delay = maxVerifyDelay
	}
	return &JobManager{
		manager:          manager,
		baseOpts:         baseOpts,
		verifyRetries:    retries,
		verifyRetryDelay: delay,
		jobs:             make(map[string]*appJobEntry),
		activeByTarget:   make(map[string]string),
		activeByLock:     make(map[string]string),
		watchers:         make(map[string]map[chan JobEvent]struct{}),
		allWatchers:      make(map[chan JobEvent]struct{}),
	}
}

// SetOnJobChanged 注册作业状态变更回调（供统一任务中心实时同步使用）。
func (m *JobManager) SetOnJobChanged(fn func(JobView)) {
	m.mu.Lock()
	m.onJobChanged = fn
	m.mu.Unlock()
}

func (m *JobManager) nowTime() time.Time {
	return (&m.baseOpts).nowTime()
}

func normalizeLifecycleKind(raw string) string {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "ide" {
		return "desktop"
	}
	if kind == "desktop" || kind == "cli" {
		return kind
	}
	return ""
}

func normalizeLifecycleAction(raw string, explicit bool) string {
	if !explicit && raw == "" {
		return "install"
	}
	action := strings.ToLower(strings.TrimSpace(raw))
	switch action {
	case "install", "update", "uninstall":
		return action
	default:
		return ""
	}
}

func lifecycleActionLabel(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "install":
		return "安装"
	case "update":
		return "更新"
	case "uninstall":
		return "卸载"
	default:
		return "操作"
	}
}

func isJobTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "succeeded", "failed", "cancelled":
		return true
	default:
		return false
	}
}

// ResolveTarget 归一 appId / provider / kind / action，规则与 Node app-install-job-manager 一致。
func (m *JobManager) ResolveTarget(input InstallInput) *InstallTarget {
	return ResolveInstallTarget(input)
}

// ResolveInstallTarget 解析并校验应用安装生命周期目标。
func ResolveInstallTarget(input InstallInput) *InstallTarget {
	explicitAction := input.Action != ""
	// 调用方可通过 Provider 字段显式区分，但 Action 若需区分布尔"未传 vs 传空"，由 HTTP DTO 层转为空格占位符。
	if input.Action == " " {
		return nil
	}
	action := normalizeLifecycleAction(input.Action, explicitAction)
	if action == "" {
		return nil
	}
	appID := strings.ToLower(strings.TrimSpace(input.AppID))
	provider := strings.ToLower(strings.TrimSpace(input.Provider))
	kind := normalizeLifecycleKind(input.Kind)

	if appID != "" {
		if strings.HasSuffix(appID, "-desktop") {
			if provider == "" {
				provider = strings.TrimSuffix(appID, "-desktop")
			}
			if kind == "" {
				kind = "desktop"
			}
		} else if getIDEClient(appID) != nil {
			if provider == "" {
				provider = appID
			}
			kind = "desktop"
		} else {
			if provider == "" {
				provider = appID
			}
			if kind == "" {
				kind = "cli"
			}
		}
	}
	if provider == "" || kind == "" {
		return nil
	}
	resolvedAppID := appID
	if resolvedAppID == "" {
		if kind == "desktop" {
			resolvedAppID = provider + "-desktop"
		} else {
			resolvedAppID = provider
		}
	}
	return &InstallTarget{
		AppID:    resolvedAppID,
		Provider: provider,
		Kind:     kind,
		Action:   action,
		Key:      kind + ":" + provider,
	}
}

func (m *JobManager) effectiveOpts(input InstallInput) Options {
	opts := m.baseOpts
	if strings.TrimSpace(input.InstalledPath) != "" {
		opts.InstalledPath = strings.TrimSpace(input.InstalledPath)
	}
	return opts
}

// CanInstall 返回目标应用在当前平台是否具备可执行的生命周期计划。
func (m *JobManager) CanInstall(input InstallInput) bool {
	target := m.resolveTarget(input)
	if target == nil {
		return false
	}
	if app := findPluginApp(m.effectiveOpts(input), target.AppID); app != nil {
		if !app.SupportsPlatform(appinstall.CurrentPlatform()) {
			return false
		}
		return app.SupportsAction(target.Action)
	}
	spec := getInstaller(target.Provider)
	if spec == nil {
		return false
	}
	opts := m.effectiveOpts(input)
	if target.Kind == "desktop" {
		return len(ResolveLifecyclePlans(target.Provider, target.Kind, target.Action, opts, "", nil)) > 0
	}
	if !isCLIInstallSupported(target.Provider) {
		return false
	}
	return len(ResolveLifecyclePlans(target.Provider, target.Kind, target.Action, opts, "", nil)) > 0
}

// Plan 返回目标应用生命周期操作的命令预览，不执行实际安装/更新/卸载。
func (m *JobManager) Plan(input InstallInput) PlanResponse {
	if input.Action == " " || normalizeLifecycleAction(input.Action, input.Action != "") == "" {
		return PlanResponse{OK: false, Error: "invalid_lifecycle_action"}
	}
	target := m.resolveTarget(input)
	if target == nil {
		return PlanResponse{OK: false, Error: "invalid_install_target"}
	}
	if app := findPluginApp(m.effectiveOpts(input), target.AppID); app != nil {
		if !m.CanInstall(input) {
			return PlanResponse{OK: false, Error: target.Action + "_not_supported"}
		}
		return PlanResponse{
			OK:       true,
			AppID:    target.AppID,
			Provider: target.Provider,
			Kind:     target.Kind,
			Action:   target.Action,
			Key:      target.Key,
			Label:    "插件执行" + lifecycleActionLabel(target.Action) + "：" + app.Name,
			Message:  "安装逻辑由插件 " + app.PluginID + " 执行",
		}
	}
	spec := getInstaller(target.Provider)
	if spec == nil {
		return PlanResponse{OK: false, Error: "provider_installer_unavailable"}
	}
	if target.Kind == "cli" && !isCLIInstallSupported(target.Provider) {
		return PlanResponse{OK: false, Error: "cli_not_supported"}
	}
	if !m.CanInstall(input) {
		return PlanResponse{OK: false, Error: target.Action + "_not_supported"}
	}
	proxySelector := strings.TrimSpace(input.Proxy)
	if proxySelector != "" {
		if !strings.Contains(proxySelector, "://") {
			if m.baseOpts.ProxyResolver == nil {
				return PlanResponse{
					OK: false, Error: "proxy_selector_unsupported",
					Message: "当前 Server 不支持命名代理选择器；请改用 HTTP(S) 代理 URL 或直连。",
				}
			}
		} else if _, err := updateproxy.Environment(nil, proxySelector); err != nil {
			return PlanResponse{OK: false, Error: "invalid_proxy", Message: err.Error()}
		}
	}
	opts := PinInstallSource(m.effectiveOpts(input), target.Provider, target.Kind)
	opts = adoptExistingInstall(target.Provider, target.Kind, target.Action, opts)
	var installedPath string
	var installedRecord *DesktopRecord
	if target.Action != "install" {
		if target.Kind == "cli" {
			installedPath = ResolveProviderCLIPath(target.Provider, opts)
		} else {
			installedRecord = FindDesktopClientRecord(context.Background(), target.Provider, opts)
		}
	}
	rawPlans := ResolveLifecyclePlans(target.Provider, target.Kind, target.Action, opts, installedPath, installedRecord)
	_, hostExecutor := opts.Executor.(hostexec.Executor)
	_, hostPointer := opts.Executor.(*hostexec.Executor)
	var prepareManager bool
	var message string
	if (opts.Executor == nil || hostExecutor || hostPointer) && len(rawPlans) > 0 && !planManagerAvailable(opts, rawPlans[0]) {
		prepareManager = canPrepareSourceManager(opts, rawPlans[0])
		if !prepareManager {
			return PlanResponse{OK: false, InstallMethod: opts.InstallMethod, InstallPath: opts.InstallSourcePath,
				Error: "install_manager_unavailable", Message: sourceManagerPrerequisite(rawPlans[0])}
		}
		message = "执行时会准备 " + methodLabel(opts.InstallMethod) + "，然后使用该工具完成操作。"
	}
	plans := make([]LifecyclePlan, 0, len(rawPlans))
	for _, item := range rawPlans {
		args := item.Args
		if args == nil {
			args = []string{}
		}
		plans = append(plans, LifecyclePlan{
			ID:      item.ID,
			Label:   item.Label,
			Command: item.Command,
			Args:    append([]string(nil), args...),
		})
	}
	return PlanResponse{
		OK:             true,
		AppID:          target.AppID,
		Provider:       target.Provider,
		Kind:           target.Kind,
		Action:         target.Action,
		Key:            target.Key,
		Label:          target.Provider + " " + lifecycleActionLabel(target.Action),
		Plans:          plans,
		PrepareManager: prepareManager,
		Message:        message,
		Proxy:          proxySelector,
		InstallMethod:  opts.InstallMethod,
		InstallPath:    opts.InstallSourcePath,
	}
}

// Start 创建并异步执行一条应用安装/更新/卸载作业，同目标并发请求幂等复用活跃作业。
func (m *JobManager) Start(ctx context.Context, input InstallInput) JobStartResult {
	if input.Action == " " || normalizeLifecycleAction(input.Action, input.Action != "") == "" {
		return JobStartResult{OK: false, Error: "invalid_lifecycle_action"}
	}
	target := m.resolveTarget(input)
	if target == nil {
		return JobStartResult{OK: false, Error: "invalid_install_target"}
	}
	if findPluginApp(m.effectiveOpts(input), target.AppID) == nil {
		pinned := PinInstallSource(m.effectiveOpts(input), target.Provider, target.Kind)
		target.sourceMethod, target.sourcePath = pinned.InstallMethod, pinned.InstallSourcePath
		if input.ExpectedInstallMethod != "" && (input.ExpectedInstallMethod != target.sourceMethod || input.ExpectedInstallPath != target.sourcePath) {
			return JobStartResult{OK: false, Error: "install_source_changed", Message: "安装来源已变更，请重新确认计划。"}
		}
		spec := getInstaller(target.Provider)
		if spec == nil {
			return JobStartResult{OK: false, Error: "provider_installer_unavailable"}
		}
		if target.Kind == "cli" && !isCLIInstallSupported(target.Provider) {
			return JobStartResult{OK: false, Error: "cli_not_supported"}
		}
	}
	if !m.CanInstall(input) {
		return JobStartResult{OK: false, Error: target.Action + "_not_supported"}
	}

	// 代理租约可能涉及 SSH / 代理内核，必须在作业锁之外获取；否则一次失败的
	// 选择器会把整个 JobManager 卡在 m.mu 上。
	proxyURL, proxyName, proxyRelease, proxyErrCode, proxyErrMessage, proxyAnonymous := m.resolveInstallProxy(ctx, input.Proxy)
	if proxyErrCode != "" {
		return JobStartResult{OK: false, Error: proxyErrCode, Message: proxyErrMessage}
	}
	input.ProxyURL = proxyURL
	input.ProxyName = proxyName
	input.ProxyAnonymousURL = proxyAnonymous

	m.mu.Lock()
	m.pruneLocked()
	if activeID := m.activeByTarget[target.Key]; activeID != "" {
		if entry := m.jobs[activeID]; entry != nil && !isJobTerminalStatus(entry.job.Status) {
			snap := cloneAppJobView(entry.job)
			m.mu.Unlock()
			if proxyRelease != nil {
				proxyRelease()
			}
			return JobStartResult{OK: true, Accepted: true, AlreadyRunning: true, Job: &snap}
		}
		delete(m.activeByTarget, target.Key)
	}
	lockKey := installsource.LockKey(target.Provider, target.Kind)
	if activeID := m.activeByLock[lockKey]; activeID != "" {
		if entry := m.jobs[activeID]; entry != nil && !isJobTerminalStatus(entry.job.Status) {
			otherProvider := entry.job.Provider
			m.mu.Unlock()
			if proxyRelease != nil {
				proxyRelease()
			}
			return JobStartResult{
				OK:      false,
				Error:   "shared_binary_busy",
				Message: fmt.Sprintf("同家族 CLI（%s）正在执行安装或更新，请等待当前任务结束后再操作。", otherProvider),
			}
		}
		delete(m.activeByLock, lockKey)
	}

	nowMs := m.nowTime().UnixMilli()
	id := "app-install-" + newAppUUID()
	kindTitle := "CLI"
	if target.Kind == "desktop" {
		kindTitle = "Desktop"
	}
	job := JobView{
		ID:       id,
		Source:   "app-install",
		TaskName: fmt.Sprintf("%s %s %s", target.Provider, kindTitle, lifecycleActionLabel(target.Action)),
		AppID:    target.AppID,
		Provider: target.Provider,
		Kind:     target.Kind,
		Action:   target.Action,
		Status:   "queued",
		Phase:    "queued",
		Progress: JobProgress{
			Percent: 0,
			Label:   "等待安装任务开始",
		},
		Proxy:     installProxyLabel(input),
		Attempts:  []AttemptView{},
		CreatedAt: nowMs,
		UpdatedAt: nowMs,
	}
	m.jobs[id] = &appJobEntry{job: job, release: proxyRelease}
	m.activeByTarget[target.Key] = id
	m.activeByLock[lockKey] = id
	snap := cloneAppJobView(job)
	m.mu.Unlock()

	m.notify(snap)
	go m.runJob(id, target, input)
	return JobStartResult{OK: true, Accepted: true, AlreadyRunning: false, Job: &snap}
}

// Get 查询单个安装作业快照。
func (m *JobManager) Get(jobID string) *JobView {
	id := strings.TrimSpace(jobID)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	entry := m.jobs[id]
	if entry == nil {
		return nil
	}
	snap := cloneAppJobView(entry.job)
	return &snap
}

// ListActive 列出所有未进入终态的安装作业，按创建时间升序。
func (m *JobManager) ListActive() []JobView {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	items := make([]JobView, 0)
	for _, entry := range m.jobs {
		if entry == nil || isJobTerminalStatus(entry.job.Status) {
			continue
		}
		items = append(items, cloneAppJobView(entry.job))
	}
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].CreatedAt < items[j-1].CreatedAt; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	return items
}

// Cancel 取消尚处于 queued 状态的安装作业。
func (m *JobManager) Cancel(jobID string) JobCancelResult {
	id := strings.TrimSpace(jobID)
	m.mu.Lock()
	entry := m.jobs[id]
	if entry == nil {
		m.mu.Unlock()
		return JobCancelResult{OK: false, Error: "job_not_found", Job: nil}
	}
	if entry.job.Status != "queued" {
		snap := cloneAppJobView(entry.job)
		m.mu.Unlock()
		return JobCancelResult{OK: false, Error: "job_not_cancellable", Job: &snap}
	}
	nowMs := m.nowTime().UnixMilli()
	entry.job.Status = "cancelled"
	entry.job.Phase = "cancelled"
	entry.job.Error = "安装任务已取消。"
	entry.job.UpdatedAt = nowMs
	entry.job.FinishedAt = &nowMs
	release := entry.release
	entry.release = nil
	delete(m.activeByTarget, entry.job.Kind+":"+entry.job.Provider)
	lockKey := installsource.LockKey(entry.job.Provider, entry.job.Kind)
	if m.activeByLock[lockKey] == id {
		delete(m.activeByLock, lockKey)
	}
	snap := cloneAppJobView(entry.job)
	m.mu.Unlock()

	if release != nil {
		release()
	}
	m.notify(snap)
	return JobCancelResult{OK: true, Job: &snap}
}

// Subscribe 订阅指定作业的状态变更；返回当前快照（未找到为 nil）及退订函数。
func (m *JobManager) Subscribe(jobID string) (<-chan JobEvent, *JobView, func()) {
	id := strings.TrimSpace(jobID)
	m.mu.Lock()
	entry := m.jobs[id]
	if entry == nil {
		m.mu.Unlock()
		return nil, nil, func() {}
	}
	snap := cloneAppJobView(entry.job)
	ch := make(chan JobEvent, 32)
	set := m.watchers[id]
	if set == nil {
		set = make(map[chan JobEvent]struct{})
		m.watchers[id] = set
	}
	set[ch] = struct{}{}
	m.mu.Unlock()

	cancel := func() {
		m.mu.Lock()
		if s := m.watchers[id]; s != nil {
			delete(s, ch)
			if len(s) == 0 {
				delete(m.watchers, id)
			}
		}
		m.mu.Unlock()
	}
	return ch, &snap, cancel
}

// SubscribeAll 订阅所有应用安装作业的变更，供任务中心 SSE 使用。
func (m *JobManager) SubscribeAll() (<-chan JobEvent, func()) {
	ch := make(chan JobEvent, 64)
	m.mu.Lock()
	m.allWatchers[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.allWatchers, ch)
		m.mu.Unlock()
	}
}

func (m *JobManager) runJob(jobID string, target *InstallTarget, input InstallInput) {
	defer m.releaseJobProxy(jobID)
	ctx := context.Background()
	m.mu.Lock()
	entry := m.jobs[jobID]
	if entry == nil || entry.job.Status == "cancelled" {
		m.mu.Unlock()
		return
	}
	entry.job.Status = "running"
	entry.job.Phase = "installing"
	entry.job.Progress = JobProgress{Percent: 1, Label: lifecycleActionLabel(target.Action) + "任务已开始"}
	entry.job.UpdatedAt = m.nowTime().UnixMilli()
	startSnap := cloneAppJobView(entry.job)
	m.mu.Unlock()
	m.notify(startSnap)

	opts := m.effectiveOpts(input)
	var finalErr string
	var finalResult *JobResultView
	succeeded := false

	defer func() {
		m.finalizeJob(jobID, target, succeeded, finalResult, finalErr)
	}()

	if input.ProxyURL != "" {
		proxyEnv, proxyErr := updateproxy.Environment(opts.Env, input.ProxyURL)
		if proxyErr != nil {
			finalErr = "invalid_proxy: " + proxyErr.Error()
			return
		}
		opts.Env = proxyEnv
	}

	if target.sourceMethod != "" {
		opts.InstallMethod, opts.InstallSourcePath = target.sourceMethod, target.sourcePath
		locked, release, err := beginInstallSourceMutation(target.Provider, target.Kind, opts)
		if err != nil {
			finalErr = err.Error()
			return
		}
		defer release()
		opts = adoptExistingInstall(target.Provider, target.Kind, target.Action, locked)
		if target.Action != "install" && opts.InstallSourcePath == "" {
			finalErr = "所选来源未检测到已安装程序"
			return
		}
	}
	spec := getInstaller(target.Provider)
	if findPluginApp(opts, target.AppID) == nil {
		if spec == nil {
			finalErr = "provider_installer_unavailable:" + target.Provider
			return
		}
		if target.Kind == "cli" && !isCLIInstallSupported(target.Provider) {
			finalErr = "cli_not_supported:" + target.Provider
			return
		}
	}

	if target.Kind == "cli" && target.Action != "uninstall" && spec != nil && spec.CLI != nil && usesNodeForInstall(opts.InstallMethod) {
		if gateAttempt, gateErr := m.checkCLIMinNodeVersion(ctx, spec.CLI, opts); gateAttempt != nil {
			m.appendAttempt(jobID, *gateAttempt, 0, gateAttempt.Label)
			finalErr = gateErr
			return
		}
	}

	// 显式指定代理的作业只跑一轮：用户选定的出口失败就不能自动换出口，
	// 那会静默改变出口 IP。只有「没指定代理」的作业才走自动兜底。
	if input.Proxy != "" {
		// 显式代理也要把匿名入口交给计划构建：winget 一类客户端只能用无认证代理。
		opts.AnonymousProxyURL = input.ProxyAnonymousURL
		outcome := m.runLifecyclePlans(ctx, jobID, target, opts, true)
		succeeded, finalResult, finalErr = outcome.ok, outcome.result, outcome.err
		return
	}
	outcome := m.runWithAutoEgress(ctx, jobID, target, opts)
	succeeded, finalResult, finalErr = outcome.ok, outcome.result, outcome.err
}

// lifecycleOutcome 是一轮生命周期计划执行的完整结果。
//
// 单独成类型而不是散落成多个返回值：自动代理每一轮都要完整复现「计划失败
// 文案 + 成功结果」，用零散变量会在轮次之间串味。
type lifecycleOutcome struct {
	ok     bool
	err    string
	result *JobResultView
}

// runLifecyclePlans 解析并执行一次生命周期计划。
//
// proxyActive 表示本轮是否真的配了代理：Windows 上它决定是否接受官方安装器
// （无法保证全部下载走代理的安装器必须拒绝）。每次轮换后按本轮的实际情况重算，
// 不能沿用作业创建时的判定。
func (m *JobManager) runLifecyclePlans(
	ctx context.Context,
	jobID string,
	target *InstallTarget,
	opts Options,
	proxyActive bool,
) lifecycleOutcome {
	// 插件应用在代理轮换**之内**执行：它需要拿到无认证 loopback 出口
	// （opts.AnonymousProxyURL）。先前把它放在 runJob 最外层，既绕过了自动
	// 代理轮换，又把带凭据的 input.ProxyURL 交给插件——而契约校验会拒绝
	// 带 userinfo 的地址，等于有代理时插件应用必然失败。
	if findPluginApp(opts, target.AppID) != nil {
		ok, result, errMessage := m.runPluginJob(ctx, jobID, target, opts)
		return lifecycleOutcome{ok: ok, err: errMessage, result: result}
	}
	var installedPath string
	var installedRecord *DesktopRecord
	if target.Action != "install" {
		if target.Kind == "cli" {
			installedPath = ResolveProviderCLIPath(target.Provider, opts)
		} else {
			installedRecord = FindDesktopClientRecord(ctx, target.Provider, opts)

		}
	}
	plans := ResolveLifecyclePlans(target.Provider, target.Kind, target.Action, opts, installedPath, installedRecord)
	if len(plans) == 0 {
		if target.Action == "install" && target.Kind == "desktop" {
			return lifecycleOutcome{err: BuildDesktopInstallHint(target.Provider, opts)}
		}
		return lifecycleOutcome{err: "应用生命周期配置异常，请刷新资源清单后重试。"}
	}
	// Proxy settings and retries apply only to the selected installation source.
	if proxyActive && resolvePlatform(opts) == platformWindows {
		var wingetNote string
		plans, wingetNote = EnsureWingetProxy(ctx, plans, opts, func(message string) {
			m.updateProgress(jobID, 8, message)
		})
		if wingetNote != "" {
			m.updateProgress(jobID, 8, "winget 代理未启用（"+wingetNote+"）；将跳过 winget 计划")
		}
	}
	if proxyActive && resolvePlatform(opts) == platformWindows {
		kept := make([]LifecyclePlan, 0, len(plans))
		var skipped []string
		for _, plan := range plans {
			if planHonorsProxy(plan) {
				kept = append(kept, plan)
				continue
			}
			skipped = append(skipped, nonEmpty(plan.Label, plan.ID))
		}
		if len(kept) == 0 {
			return lifecycleOutcome{err: fmt.Sprintf("%v: 此 Windows 安装器（%s）不能保证所有下载使用代理；请改用支持代理的官方原生命令，不会修改系统代理或回落直连", ErrEgressUnsupported, strings.Join(skipped, "、"))}
		}
		if len(skipped) > 0 {
			m.updateProgress(jobID, 10, "已跳过不支持代理的安装器："+strings.Join(skipped, "、"))
		}
		plans = kept
	}

	var errs []string
	for _, plan := range plans {
		m.updateProgress(jobID, 15, nonEmpty(plan.Label, "正在执行"+lifecycleActionLabel(target.Action)+"计划"))
		attempt, resultView, ok := m.executePlanWithBackoff(
			ctx,
			target,
			plan,
			opts,
			func(att AttemptView, attOK bool) {
				pct := 70
				if attOK {
					pct = 85
				}
				m.appendAttempt(jobID, att, pct, nonEmpty(att.Label, plan.Label))
			},
			func(nextAttempt, totalAttempts int, delay time.Duration, errMsg string) {
				note := fmt.Sprintf("执行或校验失败，%s 后进行第 %d/%d 次退避重试", delay, nextAttempt, totalAttempts)
				if delay <= 0 {
					note = fmt.Sprintf("执行或校验失败，正在进行第 %d/%d 次重试", nextAttempt, totalAttempts)
				}
				m.updateProgress(jobID, 35, note)
			},
		)
		if ok {
			if target.Action == "uninstall" {
				if err := clearInstalledSource(target.Provider, target.Kind, opts.InstallMethod, opts); err != nil {
					return lifecycleOutcome{err: err.Error()}
				}
			} else if resultView != nil {
				path := nonEmpty(resultView.CLIPath, resultView.ExecutablePath)
				if err := bindInstalledSource(target.Provider, target.Kind, opts.InstallMethod, path, opts); err != nil {
					return lifecycleOutcome{err: err.Error()}
				}
			}
			return lifecycleOutcome{ok: true, result: resultView}
		}
		if attempt.Error != "" {
			errs = append(errs, attempt.Error)
		}
	}
	if len(errs) > 0 {
		return lifecycleOutcome{err: strings.Join(errs, "; ")}
	}
	return lifecycleOutcome{err: "安装完成后未检测到目标应用。"}
}

// runWithAutoEgress 直连失败于网络层后，按服务端候选顺序启用并轮换受管出口。
//
// 与 CLI 入口共用 updateproxy.RetryWithEgress：判定「什么算网络失败」、试过哪个
// 出口、谁负责释放租约都只有一份实现。作业已在自己的 goroutine 里运行，因此
// 这里申请租约不会阻塞 HTTP 请求。
func (m *JobManager) runWithAutoEgress(
	ctx context.Context,
	jobID string,
	target *InstallTarget,
	opts Options,
) lifecycleOutcome {
	provider := m.baseOpts.EgressAutoProxy
	if provider == nil {
		return m.runLifecyclePlans(ctx, jobID, target, opts, false)
	}
	rotation := provider(func(message string) {
		// 轮换告知必须同时进 attempts 与进度：进度 label 会被后续计划覆盖，
		// 只写进度的话用户在任务队列里看不到「用了哪个出口」；attempts 是
		// 追加式的，能看到完整序列。
		text := strings.TrimPrefix(strings.TrimSpace(message), "[aih] ")
		if text == "" {
			return
		}
		m.appendAttempt(jobID, AttemptView{ID: "egress", Label: text, OK: true}, 0, text)
	})
	outcome, used, err := updateproxy.RetryWithEgress(
		ctx, rotation, defaultAutoEgressAttempts,
		func(runErr error) (string, bool) {
			return providercliupgrade.EgressFailureReason(runErr.Error())
		},
		func(endpoint updateproxy.EgressEndpoint) (lifecycleOutcome, error) {
			runOpts := opts
			if endpoint.URL != "" {
				proxyEnv, envErr := updateproxy.Environment(runOpts.Env, endpoint.URL)
				if envErr != nil {
					return lifecycleOutcome{}, envErr
				}
				runOpts.Env = proxyEnv
			}
			// 匿名入口交给计划构建：winget 一类客户端只能用无认证代理。
			runOpts.AnonymousProxyURL = endpoint.AnonymousURL
			result := m.runLifecyclePlans(ctx, jobID, target, runOpts, endpoint.URL != "")
			if result.ok {
				return result, nil
			}
			return result, errors.New(result.err)
		},
	)
	if err != nil {
		// planErr 保留最后一轮的原始失败文案；err 额外带上了自动代理的说明。
		if outcome.err == "" {
			return lifecycleOutcome{err: err.Error()}
		}
		return lifecycleOutcome{err: outcome.err + "；" + err.Error()}
	}
	if used.Name != "" {
		// 作业视图的 Proxy 建单时来自用户输入，自动出口是后来才定的：
		// 不回写的话任务队列会显示「未使用代理」，与事实不符。
		m.noteJobProxy(jobID, used.Name, used.Identity)
		m.updateProgress(jobID, 90, "经代理 "+used.Name+" 完成")
	}
	return outcome
}

// noteJobProxy 把实际使用的出口写进作业视图，并回写健康账本。
//
// 回写让下一次自动代理能从「上次成功的出口」开始，而不是永远按同一顺序试探；
// 它复用账本既有的 uses/successes 事实，不新增存储。
func (m *JobManager) noteJobProxy(jobID string, name string, identity string) {
	display := strings.Join(strings.Fields(name), " ")
	nowMs := m.nowTime().UnixMilli()
	m.mu.Lock()
	entry := m.jobs[jobID]
	if entry != nil {
		entry.job.Proxy = display
		entry.job.UpdatedAt = nowMs
	}
	m.mu.Unlock()
	if m.baseOpts.RecordEgressOutcome != nil {
		m.baseOpts.RecordEgressOutcome(name, identity, true, "")
	}
}

func (m *JobManager) executeSinglePlan(ctx context.Context, target *InstallTarget, plan LifecyclePlan, opts Options) (AttemptView, *JobResultView, bool) {
	return m.executeSinglePlanAttempt(ctx, target, plan, opts, false)
}

func (m *JobManager) executeSinglePlanAttempt(ctx context.Context, target *InstallTarget, plan LifecyclePlan, opts Options, isRetry bool) (AttemptView, *JobResultView, bool) {
	var releaseManager func()
	var prepareErr error
	opts, releaseManager, prepareErr = prepareSourceManager(ctx, plan, opts)
	if prepareErr != nil {
		return AttemptView{ID: plan.ID, Label: plan.Label, Error: prepareErr.Error()}, nil, false
	}
	defer releaseManager()
	if opts.InstallMethod == "npm" && target.Provider == "codex" && target.Kind == "cli" && target.Action == "uninstall" && legacyCodexSelection(opts.InstallSourcePath, opts) {
		attempt := AttemptView{ID: plan.ID, Label: plan.Label}
		if err := retireLegacyCodex(opts); err != nil {
			attempt.Error = err.Error()
			return attempt, nil, false
		}
		attempt.OK = true
		return attempt, &JobResultView{Installed: false}, true
	}
	timeout := plan.Timeout
	if timeout <= 0 {
		timeout = defaultPlanExecTimeout
	}
	// 安装脚本依赖的 jq 可能被宿主 PATH 里的坏副本挡住（见 jq_path.go）。
	plan = withUsableJQScript(ctx, plan, opts)
	execEnv := mergePlanEnv(opts.Env, plan.Env)
	execEnv = withUsableJQPath(ctx, execEnv, opts)
	beforeSources := ScanAppInstallations(ctx, target.Provider, target.Kind, opts)
	if !isRetry && opts.InstallSourcePath != "" {
		found := false
		for _, item := range beforeSources {
			if item.Method == opts.InstallMethod && sameInstallationPath(item.Path, opts.InstallSourcePath) {
				found = true
				break
			}
		}
		// A selected installation whose payload is broken (for example an npm
		// package that lost its platform package) is absent from the inventory
		// because it cannot run. It is still the recorded instance and the only
		// one a repair may touch; refusing here would make repair impossible.
		if !found && !recordedSourceEntry(target.Provider, target.Kind, opts) {
			return AttemptView{ID: plan.ID, Label: plan.Label, Error: "选定的安装路径已不存在或归属已改变，请重新扫描。"}, nil, false
		}
	}
	if err := scopeSourceManager(ctx, target, &plan, opts); err != nil {
		return AttemptView{ID: plan.ID, Label: plan.Label, Error: err.Error()}, nil, false
	}
	if err := preserveSharedCodexBin(ctx, target, &plan, opts); err != nil {
		return AttemptView{ID: plan.ID, Label: plan.Label, Error: err.Error()}, nil, false
	}
	if err := clearNPMRetiredPackage(ctx, target, plan, opts); err != nil {
		return AttemptView{ID: plan.ID, Label: plan.Label, Error: err.Error()}, nil, false
	}
	prepareSharedCLIBinaryInstall(ctx, target, plan, opts)
	plan = rewriteStaleHomebrewCaskInstall(plan, target, beforeSources, opts)
	res := runSourceManager(ctx, plan, opts, planExecOptionsForTarget(timeout, target, opts, execEnv, nil))
	if !res.OK && verifiedWinGetCodexNoUpdate(ctx, target, plan, opts, res) {
		res.OK = true
	}
	// 镜像同步滞后时 npm 会报 notarget/ETARGET（包或版本还没同步）；同一计划
	// 换官方源再跑一次，避免「镜像少一个版本就让整个 CLI 装不上」。
	if !res.OK && npmResolutionFailure(res) {
		if fallback, ok := planWithOfficialNPMRegistry(plan); ok {
			plan = fallback
			execEnv = mergePlanEnv(opts.Env, plan.Env)
			execEnv = withUsableJQPath(ctx, execEnv, opts)
			res = runSourceManager(ctx, plan, opts, planExecOptionsForTarget(timeout, target, opts, execEnv, nil))
		}
	}
	attempt := AttemptView{
		ID:    plan.ID,
		Label: plan.Label,
		OK:    res.OK,
	}
	if !res.OK {
		detail := formatExecFailure(res)
		for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY"} {
			if address := envLookup(execEnv, key); address != "" {
				detail = updateproxy.Redact(detail, address)
			}
		}
		attempt.Error = truncateJobString(detail, 500)
		return attempt, nil, false
	}

	if target.Kind == "desktop" && target.Action != "uninstall" {
		if marker := extractInstalledPath(res); marker != "" {
			opts.InstalledPath = marker
		}
	}
	var path string
	var err error
	if target.Kind == "cli" && target.Provider == "codex" && opts.InstallMethod == "npm" && target.Action != "uninstall" {
		path, err = verifyCodexNPM(ctx, plan, opts)
	} else {
		path, err = m.verifySourceMutation(ctx, target, opts, beforeSources)
	}
	if err != nil {
		attempt.OK, attempt.Error = false, err.Error()
		return attempt, nil, false
	}
	result := &JobResultView{Installed: target.Action != "uninstall"}
	if target.Provider == "codex" && target.Kind == "cli" && target.Action == "update" && opts.InstallMethod == "scoop" {
		result.Message = retireScoopCodexVersions(path, opts)
	}
	if target.Kind == "desktop" {
		result.ExecutablePath = path
	} else {
		result.CLIPath = path
	}
	return attempt, result, true
}

func (m *JobManager) checkCLIMinNodeVersion(ctx context.Context, cli *cliDescriptor, opts Options) (*AttemptView, string) {
	if cli == nil || strings.TrimSpace(cli.MinNodeVersion) == "" {
		return nil, ""
	}
	required, ok := parseVersionTuple(cli.MinNodeVersion)
	if !ok {
		return nil, ""
	}
	nodeVerText := strings.TrimSpace(opts.NodeVersion)
	if nodeVerText == "" {
		nodeCmd := strings.TrimSpace(opts.NodeExecPath)
		if nodeCmd == "" {
			nodeCmd = "node"
		}
		res := (&opts).exec().Run(ctx, nodeCmd, []string{"--version"}, environment.ExecOptions{
			Timeout: 3 * time.Second,
			Env:     opts.Env,
		})
		if res.OK {
			nodeVerText = strings.TrimSpace(res.Stdout)
		}
	}
	current, ok := parseVersionTuple(nodeVerText)
	if !ok {
		return nil, ""
	}
	for i := 0; i < 3; i++ {
		if current[i] > required[i] {
			return nil, ""
		}
		if current[i] < required[i] {
			need := fmt.Sprintf("%d.%d.%d", required[0], required[1], required[2])
			have := fmt.Sprintf("%d.%d.%d", current[0], current[1], current[2])
			msg := fmt.Sprintf("需要 Node %s 或更高版本，当前是 %s。请先升级 Node（例如 nvm install 22 && nvm alias default 22），再重启 aih server 后重试。", need, have)
			return &AttemptView{
				ID:    "node_version_gate",
				Label: fmt.Sprintf("检查 Node 版本（需要 ≥ %s）", need),
				OK:    false,
				Error: msg,
			}, msg
		}
	}
	return nil, ""
}

// resolveInstallProxy 把选择器换成任务期 HTTP(S) 代理。
//
// 分类边界：含 "://" 的输入是调用方给出的 URL；其余值必须由 ProxyResolver
// 在本机换取租约（CLI 用管理面 lease，WebUI 作业用进程内 LeaseManager）。
func (m *JobManager) resolveInstallProxy(ctx context.Context, selector string) (string, string, func(), string, string, string) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return "", "", nil, "", "", ""
	}
	proxyURL := selector
	name := ""
	anonymous := ""
	var release func()
	if !strings.Contains(selector, "://") {
		if m.baseOpts.ProxyResolver == nil {
			return "", "", nil, "proxy_selector_unsupported",
				"当前 Server 不支持命名代理选择器；请改用 HTTP(S) 代理 URL 或直连。", ""
		}
		lease, err := m.baseOpts.ProxyResolver(ctx, selector)
		if err != nil {
			return "", "", nil, "proxy_unavailable", err.Error(), ""
		}
		proxyURL, name, release = lease.URL, lease.Name, lease.Release
		// 裸 URL 没有匿名入口：调用方给的地址自带凭据与否由它自己决定。
		anonymous = lease.AnonymousURL
	}
	if _, err := updateproxy.Environment(nil, proxyURL); err != nil {
		if release != nil {
			release()
		}
		return "", "", nil, "invalid_proxy", err.Error(), ""
	}
	return proxyURL, name, release, "", "", anonymous
}

func (m *JobManager) releaseJobProxy(jobID string) {
	m.mu.Lock()
	entry := m.jobs[jobID]
	var release func()
	if entry != nil {
		release = entry.release
		entry.release = nil
	}
	m.mu.Unlock()
	if release != nil {
		release()
	}
}

// installProxyLabel 只用于展示：命名代理显示名称，URL 去掉凭据。
func installProxyLabel(input InstallInput) string {
	if strings.TrimSpace(input.ProxyName) != "" {
		return input.ProxyName
	}
	raw := strings.TrimSpace(input.Proxy)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "自定义代理"
	}
	parsed.User = nil
	return parsed.String()
}

func (m *JobManager) finalizeJob(jobID string, target *InstallTarget, succeeded bool, result *JobResultView, errMsg string) {
	nowMs := m.nowTime().UnixMilli()
	m.mu.Lock()
	entry := m.jobs[jobID]
	if entry == nil {
		m.mu.Unlock()
		return
	}
	if entry.job.Status == "cancelled" {
		delete(m.activeByTarget, target.Key)
		lockKey := installsource.LockKey(target.Provider, target.Kind)
		if m.activeByLock[lockKey] == jobID {
			delete(m.activeByLock, lockKey)
		}
		m.mu.Unlock()
		return
	}
	if succeeded {
		entry.job.Status = "succeeded"
		entry.job.Phase = "completed"
		entry.job.Result = result
		entry.job.Error = ""
		entry.job.Progress = JobProgress{
			Percent: 100,
			Label:   lifecycleActionLabel(target.Action) + "完成",
		}
		if result != nil && result.Message != "" {
			entry.job.Progress.Label = result.Message
		}
	} else {
		entry.job.Status = "failed"
		entry.job.Phase = "failed"
		entry.job.Error = truncateJobString(nonEmpty(errMsg, "安装完成后未检测到目标应用。"), 500)
		entry.job.Progress.Label = nonEmpty(entry.job.Error, lifecycleActionLabel(target.Action)+"失败")
	}
	entry.job.UpdatedAt = nowMs
	entry.job.FinishedAt = &nowMs
	delete(m.activeByTarget, target.Key)
	lockKey := installsource.LockKey(target.Provider, target.Kind)
	if m.activeByLock[lockKey] == jobID {
		delete(m.activeByLock, lockKey)
	}
	snap := cloneAppJobView(entry.job)
	m.mu.Unlock()

	if m.manager != nil {
		m.manager.InvalidateCache("")
	}
	m.notify(snap)
}

func (m *JobManager) updateProgress(jobID string, minPercent int, label string) {
	nowMs := m.nowTime().UnixMilli()
	m.mu.Lock()
	entry := m.jobs[jobID]
	if entry == nil || entry.job.Status == "cancelled" {
		m.mu.Unlock()
		return
	}
	if minPercent > entry.job.Progress.Percent {
		entry.job.Progress.Percent = clampPercent(minPercent)
	}
	if strings.TrimSpace(label) != "" {
		entry.job.Progress.Label = label
	}
	entry.job.UpdatedAt = nowMs
	snap := cloneAppJobView(entry.job)
	m.mu.Unlock()
	m.notify(snap)
}

func (m *JobManager) appendAttempt(jobID string, attempt AttemptView, percent int, label string) {
	nowMs := m.nowTime().UnixMilli()
	m.mu.Lock()
	entry := m.jobs[jobID]
	if entry == nil || entry.job.Status == "cancelled" {
		m.mu.Unlock()
		return
	}
	attempt.Error = truncateJobString(strings.TrimSpace(attempt.Error), 500)
	entry.job.Attempts = append(entry.job.Attempts, attempt)
	if percent > 0 {
		entry.job.Progress.Percent = clampPercent(percent)
	}
	if strings.TrimSpace(label) != "" {
		entry.job.Progress.Label = label
	}
	entry.job.UpdatedAt = nowMs
	snap := cloneAppJobView(entry.job)
	m.mu.Unlock()
	m.notify(snap)
}

func (m *JobManager) notify(job JobView) {
	ev := JobEvent{Type: "install-job", Job: &job}
	m.mu.Lock()
	cb := m.onJobChanged
	var perJob []chan JobEvent
	for ch := range m.watchers[job.ID] {
		perJob = append(perJob, ch)
	}
	var all []chan JobEvent
	for ch := range m.allWatchers {
		all = append(all, ch)
	}
	m.mu.Unlock()

	if cb != nil {
		cb(cloneAppJobView(job))
	}
	for _, ch := range perJob {
		select {
		case ch <- ev:
		default:
		}
	}
	for _, ch := range all {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (m *JobManager) pruneLocked() {
	cutoff := m.nowTime().Add(-jobRetention).UnixMilli()
	for id, entry := range m.jobs {
		if entry == nil || !isJobTerminalStatus(entry.job.Status) {
			continue
		}
		if entry.job.FinishedAt != nil && *entry.job.FinishedAt <= cutoff {
			delete(m.jobs, id)
		}
	}
}

func cloneAppJobView(src JobView) JobView {
	out := src
	out.Attempts = append([]AttemptView{}, src.Attempts...)
	if src.Result != nil {
		r := *src.Result
		if src.Result.RemovedShortcuts != nil {
			r.RemovedShortcuts = append([]string(nil), src.Result.RemovedShortcuts...)
		}
		if src.Result.RemovedRegistry != nil {
			r.RemovedRegistry = append([]string(nil), src.Result.RemovedRegistry...)
		}
		out.Result = &r
	}
	if src.FinishedAt != nil {
		f := *src.FinishedAt
		out.FinishedAt = &f
	}
	return out
}

func extractInstalledPath(res environment.RunResult) string {
	if p := extractInstalledPathFromText(res.Stdout); p != "" {
		return p
	}
	return extractInstalledPathFromText(res.Stderr)
}

func extractInstalledPathFromText(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, installedPathMarker) {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, installedPathMarker))
		val = strings.Trim(val, `"`)
		if val != "" {
			return val
		}
	}
	return ""
}

func mergePlanEnv(baseEnv, planEnv map[string]string) map[string]string {
	if len(baseEnv) == 0 && len(planEnv) == 0 {
		return nil
	}
	merged := make(map[string]string, len(baseEnv)+len(planEnv))
	for k, v := range baseEnv {
		merged[k] = v
	}
	for k, v := range planEnv {
		merged[k] = v
	}
	// Windows 上 ALL_PROXY 必须真正消失，而不是被设成空串（见
	// updateproxy.UnsetForTask）。注意 npmPlanEnv 会为 npm 显式置空一批代理
	// 变量——npm 认空串，但同一个进程环境里 curl 见到 ALL_PROXY="" 就会失败，
	// 所以这里对有凭据/为空的值一律删除，只保留真正有效的 HTTP(S)_PROXY。
	for _, key := range updateproxy.UnsetForTask(merged) {
		delete(merged, key)
	}
	return merged
}

// planExecOptions 构建一次生命周期计划的执行参数。
//
// 所有安装/更新计划的执行都必须走这里：Env 与 UnsetEnv 的搭配只有这一处推导，
// 避免再出现「某个分支记得清 ALL_PROXY、另一个分支忘了」。
func planExecOptions(timeout time.Duration, baseEnv, planEnv map[string]string) environment.ExecOptions {
	merged := mergePlanEnv(baseEnv, planEnv)
	return environment.ExecOptions{
		Timeout:  timeout,
		Env:      merged,
		UnsetEnv: updateproxy.UnsetForTask(merged),
	}
}

// planHonorsProxy 判断一条 Windows 计划能否保证所有下载走任务期代理。
//
// 分三类（真机实测结论）：
//   - npm.cmd        ：读 npm_config_proxy / HTTP(S)_PROXY —— 可代理
//   - cmd.exe + curl ：curl 读 HTTPS_PROXY —— 可代理（ALL_PROXY 已按平台移除）
//   - powershell.exe ：计划里已注入 DefaultWebProxy + Credentials —— 可代理
//   - winget.exe     ：两者都不读，死代理下仍直连 —— 不可代理
//
// 其它（原生 exe 安装器、msiexec 等）一律按不可代理处理：宁可明确拒绝，
// 也不能让用户以为走了代理。
// ensureWingetProxyPlans 确保 winget 能带 --proxy，并在必要时重新生成计划。
//
// winget 的 --proxy 需要管理员开启 ProxyCommandLineOptions（机器级设置）。
// 未开启时我们无法静默改它：通过 RunElevated 弹 UAC 征得同意，成功后再解析
// 一次计划，winget 就会带上 --proxy。
//
// 用户取消授权或没有提权通道时**不报错**：只是回到旧行为（winget 计划不可
// 代理，会在后续过滤中被剔除并点名）。这是刻意的——装个 CLI 不该因为一个
// 可选开关而整体失败。
// EnsureWingetProxy 确保 winget 能带 --proxy：必要时通过提权启用机器级开关。
//
// 抽成包级函数是因为两条执行路径都要用：WebUI 作业（JobManager）与 CLI
// （runCLILifecycle）。progress 为 nil 时不报告。
//
// 语义：**尽力而为**。没有提权通道或用户取消时返回原计划并给出说明文案，
// 不报错——装个 CLI 不该因为一个可选开关而整体失败；后续过滤会把确实无法
// 代理的 winget 计划剔除并点名。
func EnsureWingetProxy(
	ctx context.Context,
	plans []LifecyclePlan,
	opts Options,
	progress func(string),
) ([]LifecyclePlan, string) {
	report := func(message string) {
		if progress != nil {
			progress(message)
		}
	}
	// 判定依据是「有 winget 计划」而不是「计划里没 --proxy」：--proxy 是否注入
	// 取决于有没有匿名入口，而开关是否开启是另一个独立条件。先前用前者判断，
	// 于是 --proxy 已经注入、但机器开关仍关着的场景完全漏掉——那正是 winget
	// 报 exit=-1978335230 的情形。
	if !containsWingetPlan(plans) {
		return plans, ""
	}
	if wingetProxyEnabled(ctx, opts) {
		// 已经启用：把缺失的 --proxy 补上即可。
		return rebuildPlansWithProxy(plans, opts), ""
	}
	if opts.RunElevated == nil {
		return plans, "此环境没有管理员提权通道"
	}
	report("正在请求管理员权限以启用 winget 代理支持…")
	ok, cancelled, detail := opts.RunElevated(ctx, "winget settings --enable ProxyCommandLineOptions")
	if !ok {
		reason := "未获得管理员授权"
		if !cancelled && strings.TrimSpace(detail) != "" {
			reason = "启用失败：" + strings.TrimSpace(detail)
		}
		return plans, reason
	}
	report("已启用 winget 代理支持")
	return rebuildPlansWithProxy(plans, opts), ""
}

// containsWingetPlan 判断列表里是否有 winget 计划。
func containsWingetPlan(plans []LifecyclePlan) bool {
	for _, plan := range plans {
		switch strings.ToLower(filepath.Base(strings.TrimSpace(plan.Command))) {
		case "winget", "winget.exe":
			return true
		}
	}
	return false
}

// wingetProxyEnabled 查询机器级开关状态。
//
// 读不到一律按「未启用」处理：宁可多问一次管理员，也不要让 winget 带着
// --proxy 去撞 exit=-1978335230。
func wingetProxyEnabled(ctx context.Context, opts Options) bool {
	res := opts.exec().Run(ctx, "winget.exe", []string{"settings", "export"},
		environment.ExecOptions{Timeout: 10 * time.Second, Env: resolveEnvMap(opts)})
	if !res.OK {
		return false
	}
	// 只看 adminSettings 里的开关；不解析整份 JSON，避免对 winget 输出格式过度依赖。
	text := res.Stdout + res.Stderr
	idx := strings.Index(text, `"ProxyCommandLineOptions"`)
	if idx < 0 {
		return false
	}
	rest := text[idx+len(`"ProxyCommandLineOptions"`):]
	colon := strings.Index(rest, ":")
	if colon < 0 {
		return false
	}
	rest = strings.TrimSpace(rest[colon+1:])
	return strings.HasPrefix(rest, "true")
}

// rebuildPlansWithProxy 给列表里的 winget 计划补上 --proxy。
//
// 不重新解析整份计划：解析需要 provider/kind/action 等上下文，而这些在调用
// 点已经用于生成 plans；就地补参数语义等价且不引入额外状态。
func rebuildPlansWithProxy(plans []LifecyclePlan, opts Options) []LifecyclePlan {
	flags := wingetProxyFlags(opts)
	if len(flags) == 0 {
		return plans
	}
	out := make([]LifecyclePlan, 0, len(plans))
	for _, plan := range plans {
		switch strings.ToLower(filepath.Base(strings.TrimSpace(plan.Command))) {
		case "winget", "winget.exe":
			if !argsMention(plan.Args, "--proxy") {
				plan.Args = append(append([]string{}, plan.Args...), flags...)
			}
		}
		out = append(out, plan)
	}
	return out
}

// planHonorsProxy 判断一条 Windows 计划能否保证**本轮**的下载走任务期代理。
//
// 判断依据是「这个可执行文件读不读代理配置」，不是「它是不是我们写的脚本」。
// 先前按命令名白名单判，误判了两类：把「PowerShell 里用 curl.exe 下载再
// Start-Process 跑 exe」当成不可代理（其实完全受控），以及把 uv 当成不可代理
// （它读 HTTP(S)_PROXY，见官方环境变量文档）。
//
// 可代理（有依据）：
//   - npm / npm.cmd：读 npm_config_proxy 与 HTTP(S)_PROXY
//   - uv / uv.exe  ：读 HTTP(S)_PROXY
//   - cmd 计划     ：curl 读 HTTPS_PROXY
//   - PowerShell   ：计划内已注入 DefaultWebProxy（覆盖 irm 与 curl.exe）
//
// 不可代理（真机确认）：
//   - winget.exe：死代理下仍能访问源，既不读环境变量也不读 DefaultWebProxy
//
// 其余 OEM 安装器（msiexec、Inno Setup、NSIS 的 exe）分两种情形：
//   - 若计划由我们下载再执行（buildWindowsExecutableInstallPlan），下载那步
//     走 curl/Invoke-WebRequest，已受控——按可代理处理；
//   - 若是裸调用安装器让它自己联网，则无法保证，按不可代理处理。
func planHonorsProxy(plan LifecyclePlan) bool {
	command := strings.ToLower(filepath.Base(strings.TrimSpace(plan.Command)))
	switch command {
	case "winget", "winget.exe":
		// winget 只认 --proxy（且需管理员先启用 ProxyCommandLineOptions），
		// 不读环境变量也不读 DefaultWebProxy。计划里带上了 --proxy 才算受控。
		return argsMention(plan.Args, "--proxy")
	case "npm", "npm.cmd", "pnpm", "yarn", "bun", "bun.exe", "uv", "uv.exe":
		return true
	case "cmd", "cmd.exe":
		// 我们的 cmd 计划用 curl 下载；凭据在 HTTPS_PROXY 里，curl 认。
		return argsMention(plan.Args, "curl")
	case "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		// 注入了 DefaultWebProxy，或计划内自己用 curl 下载，两者都受控。
		return argsMention(plan.Args, "DefaultWebProxy") || argsMention(plan.Args, "curl")
	case "msiexec", "msiexec.exe":
		// 裸 msiexec 拉 URL 时会自己联网，我们无法注入代理。
		return false
	default:
		return false
	}
}

// argsMention 判断任一参数里出现 token（大小写不敏感）。
func argsMention(args []string, token string) bool {
	token = strings.ToLower(token)
	for _, arg := range args {
		if strings.Contains(strings.ToLower(arg), token) {
			return true
		}
	}
	return false
}

func formatExecFailure(res environment.RunResult) string {
	if msg := strings.TrimSpace(res.Message); msg != "" {
		return msg
	}
	if errText := strings.TrimSpace(res.Stderr); errText != "" {
		return errText
	}
	if outText := strings.TrimSpace(res.Stdout); outText != "" {
		return outText
	}
	if res.ExitCode != nil {
		return fmt.Sprintf("exit_%d", *res.ExitCode)
	}
	return "execution_failed"
}

func clampPercent(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

var (
	installDiagnosticURL = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
	installFailureLine   = regexp.MustCompile(`(?im)^[ \t]*(?:error:|fatal:|curl: \([0-9]+\)|npm (?:err!|error) (?:code|errno)\b)`)
)

// Package managers often print progress before the actual failure, and their
// download URLs can contain credentials or a temporary signature.
func truncateJobString(s string, maxLen int) string {
	s = installDiagnosticURL.ReplaceAllStringFunc(s, func(raw string) string {
		location, err := url.Parse(raw)
		if err != nil {
			return "[URL]"
		}
		if location.User == nil && location.RawQuery == "" && location.Fragment == "" {
			return raw
		}
		location.User, location.RawQuery, location.Fragment, location.RawFragment = nil, "", "", ""
		location.ForceQuery = false
		return location.String()
	})
	s = wintext.Normalize(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	// Keep the actionable vendor error ahead of progress banners and stack traces.
	if found := installFailureLine.FindStringIndex(s); found != nil {
		s = s[found[0]:]
		if len(s) <= maxLen {
			return s
		}
	}
	const omitted = "\n…\n"
	if maxLen <= len(omitted) {
		return strings.ToValidUTF8(s[:maxLen], "")
	}
	available := maxLen - len(omitted)
	head := available / 3
	tail := available - head
	return strings.ToValidUTF8(s[:head], "") + omitted + strings.ToValidUTF8(s[len(s)-tail:], "")
}

// ProxySupport 返回该计划对任务期代理的支持情况，用于诊断与真实核对。
// yes：计划内确有代理机制；no：完全没有（proxyActive 时会被剔除）。
func ProxySupport(plan LifecyclePlan) string {
	if planHonorsProxy(plan) {
		return "yes"
	}
	return "NO"
}

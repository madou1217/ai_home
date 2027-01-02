// Package requirementruntime 把需求卡片接到真实 AI 工作会话：调度器按顺序征召，
// 执行器直接向 chat 会话派发 turn，并把 chat 事件回写成卡片进度。
package requirementruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/requirements"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
	"github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
)

// Requirement execution retains the same operator-authorized policy in both
// legacy and staged workflows. Each staged session freezes this value at creation.
const requirementExecutionApprovalMode = "bypass"

// Scheduler 是需求调度的后台循环。
type Scheduler struct {
	service    *requirements.Service
	dispatcher requirements.Dispatcher
	clock      func() time.Time
	interval   time.Duration
	// Inspector 用于服务重启后判定卡片的会话是否仍活着；为空时跳过对账。
	Inspector       SessionInspector
	RemoteInspector func(ctx context.Context, profileID string) (SessionInspector, error)
	AIHomeDir       string
	lastReconcile   int64
	loadVersion     int64             // last observed revision, protected by runMu
	accountWaits    map[string]string // only accessed under runMu

	mu        sync.Mutex
	runMu     sync.Mutex
	cancel    context.CancelFunc
	done      chan struct{}
	lastRun   int64
	lastError string
}

// SessionInspector 是 chat 会话快照读取端口。
type SessionInspector interface {
	GetSnapshot(ctx context.Context, sessionID string) (*chatruntime.Snapshot, error)
}

// NewScheduler 创建调度器。
func NewScheduler(service *requirements.Service, dispatcher requirements.Dispatcher, clock func() time.Time) *Scheduler {
	if clock == nil {
		clock = time.Now
	}
	return &Scheduler{service: service, dispatcher: dispatcher, clock: clock, interval: 5 * time.Second}
}

// Start 启动后台循环；重复调用是幂等的。
func (scheduler *Scheduler) Start(ctx context.Context) {
	if scheduler == nil || scheduler.service == nil {
		return
	}
	scheduler.mu.Lock()
	defer scheduler.mu.Unlock()
	if scheduler.cancel != nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	scheduler.cancel = cancel
	scheduler.done = make(chan struct{})
	go scheduler.loop(runCtx, scheduler.done)
}

// Stop 停止后台循环并等待退出。
func (scheduler *Scheduler) Stop() {
	if scheduler == nil {
		return
	}
	scheduler.mu.Lock()
	cancel := scheduler.cancel
	done := scheduler.done
	scheduler.cancel = nil
	scheduler.done = nil
	scheduler.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (scheduler *Scheduler) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(scheduler.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = scheduler.RunOnce(ctx)
		}
	}
}

// RunOnce 执行一次调度扫描。
func (scheduler *Scheduler) RunOnce(ctx context.Context) (summary requirements.DispatchSummary, err error) {
	if scheduler == nil || scheduler.service == nil || scheduler.dispatcher == nil {
		return summary, fmt.Errorf("requirement scheduler unavailable")
	}
	if !scheduler.runMu.TryLock() {
		return summary, nil
	}
	defer scheduler.runMu.Unlock()
	started := scheduler.clock()
	var load requirements.Snapshot

	defer func() {
		unhealthy := err != nil || summary.LastError != "" || summary.Failed > 0 || scheduler.clock().Sub(started) >= 2*scheduler.interval
		scheduler.service.ObserveSchedulerLoad(load, unhealthy)
		scheduler.mu.Lock()
		scheduler.lastRun = requirements.NowMillis(scheduler.clock)
		previous := scheduler.lastError
		scheduler.lastError = summary.LastError
		if err != nil {
			scheduler.lastError = err.Error()
		}
		changed := previous != scheduler.lastError
		scheduler.mu.Unlock()
		if changed {
			scheduler.service.Notify()
		}
	}()

	summary.LastRun = requirements.NowMillis(scheduler.clock)
	scheduler.maybeReconcile(ctx)

	snapshot, err := scheduler.service.List(ctx)
	if err != nil {
		scheduler.service.BackoffScheduler(scheduler.loadVersion)
		return summary, err
	}
	load = snapshot
	scheduler.loadVersion = snapshot.Settings.UpdatedAt
	// Account changes have no requirement event. Wake the board only on a
	// transition; the scheduler must also observe recovery while paused.
	waits := make(map[string]string)
	for _, item := range snapshot.Requirements {
		if item.StageAccountIssue != "" {
			waits[item.ID] = item.StageAccountIssue
		}
	}
	if !maps.Equal(waits, scheduler.accountWaits) {
		scheduler.accountWaits = waits
		scheduler.service.Notify()
	}
	// Settle every outstanding claim first, including when scheduling is off.
	// A Do that just completed must be visible to the review queue before a
	// different workspace can take its slot.
	observed := false
	for i := range snapshot.Requirements {
		item := &snapshot.Requirements[i]
		if item.NeedsStageReconciliation(false) {
			observed = true
			if e := scheduler.service.ReconcileStage(ctx, item.ID, false); e != nil {
				summary.LastError = e.Error()
				scheduler.service.BackoffScheduler(snapshot.Settings.UpdatedAt)
			}
		}
	}
	if observed && snapshot.Settings.Enabled {
		snapshot, err = scheduler.service.List(ctx)
		if err != nil {
			return summary, err
		}
	}
	if !snapshot.Settings.Enabled {
		return summary, nil
	}
	if scheduler.clock().Sub(started) >= 2*scheduler.interval {
		scheduler.service.BackoffScheduler(snapshot.Settings.UpdatedAt)
	}
	snapshot, err = scheduler.advanceStages(ctx, snapshot, &summary)
	if err != nil || !snapshot.Settings.Enabled {
		return summary, err
	}
	load = snapshot
	scheduler.loadVersion = snapshot.Settings.UpdatedAt
	settings := snapshot.Settings
	summary.Scanned = len(snapshot.Requirements)
	byWorkspace := map[string][]requirements.Requirement{}
	globalActive := activeSlots(snapshot)
	for _, item := range snapshot.Requirements {
		if item.WorkspacePath == "" {
			continue
		}
		if item.Status == requirements.StatusReady {
			byWorkspace[item.WorkspacePath] = append(byWorkspace[item.WorkspacePath], item)
		}
	}
	paths := make([]string, 0, len(byWorkspace))
	for path := range byWorkspace {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	capacity := scheduler.service.EffectiveParallel(settings)
	// Service.Dispatch rechecks workspace reservations and capacity under its write lock.
	for _, path := range paths {
		ready := byWorkspace[path]
		if len(ready) == 0 {
			continue
		}
		requirements.SortRequirements(ready)
		for _, item := range ready {
			if item.Workflow == nil && (settings.Provider == "" || settings.Model == "") {
				summary.Skipped++
				continue
			}
			if item.WorkspaceBlockedBy != "" || item.StageAccountIssue != "" || globalActive >= capacity {
				summary.Skipped++
				continue
			}
			blockers, dependencyErr := scheduler.service.DependencyBlockers(ctx, item)
			if dependencyErr != nil {
				summary.Failed++
				summary.LastError = dependencyErr.Error()
				scheduler.service.BackoffScheduler(settings.UpdatedAt)
				continue
			}
			if len(blockers) > 0 {
				summary.Skipped++
				continue
			}
			dispatched, dispatchErr := scheduler.service.DispatchScheduled(ctx, scheduler.dispatcher, item)
			if dispatchErr != nil {
				if errors.Is(dispatchErr, requirements.ErrConflict) && !errors.Is(dispatchErr, requirements.ErrDependencySource) {
					summary.Skipped++
					continue
				}
				summary.Failed++
				summary.LastError = dispatchErr.Error()
				scheduler.service.BackoffScheduler(settings.UpdatedAt)
				continue
			}
			if dispatched.Status == requirements.StatusRunning {
				summary.Started++
			}
			if dispatched.OccupiesExecutionSlot() {
				globalActive++
			}
			if !item.Parallel {
				break
			}
		}
	}
	return summary, nil
}

func activeSlots(snapshot requirements.Snapshot) int {
	active := 0
	for i := range snapshot.Requirements {
		if snapshot.Requirements[i].OccupiesExecutionSlot() {
			active++
		}
	}
	return active
}

// Give existing handoffs the first opportunity in board order. Do not poll
// native evidence for a frozen candidate on every tick while the pool is full.
func (scheduler *Scheduler) advanceStages(ctx context.Context, snapshot requirements.Snapshot, summary *requirements.DispatchSummary) (requirements.Snapshot, error) {
	full := activeSlots(snapshot) >= scheduler.service.EffectiveParallel(snapshot.Settings)
	advanced := false
	for i := range snapshot.Requirements {
		item := &snapshot.Requirements[i]
		if item.StageAccountIssue != "" || item.NeedsStageReconciliation(false) || !item.NeedsStageReconciliation(true) {
			continue
		}
		if full && item.WaitingForStageSlot() {
			summary.Skipped++
			continue
		}
		advanced = true
		err := scheduler.service.ReconcileStage(ctx, item.ID, true)
		switch {
		case errors.Is(err, requirements.ErrCapacityFull):
			full = true
			summary.Skipped++
		case err != nil:
			summary.LastError = err.Error()
			scheduler.service.BackoffScheduler(snapshot.Settings.UpdatedAt)
		}
	}
	if advanced {
		// Claims and controls can race. Recount from persisted state, including
		// queued or unconfirmed launches, before considering ready work.
		return scheduler.service.List(ctx)
	}
	return snapshot, nil
}

// maybeReconcile 限制对账频率，避免每个 5s tick 都读取会话快照。
func (scheduler *Scheduler) maybeReconcile(ctx context.Context) {
	if scheduler == nil || scheduler.Inspector == nil {
		return
	}
	now := requirements.NowMillis(scheduler.clock)
	scheduler.mu.Lock()
	last := scheduler.lastReconcile
	scheduler.mu.Unlock()
	if now-last < 30_000 {
		return
	}
	scheduler.reconcileActive(ctx)
}

// reconcileActive 把重启后遗留的 active 卡片对齐到真实会话状态。
func (scheduler *Scheduler) reconcileActive(ctx context.Context) {
	if scheduler == nil || scheduler.service == nil || scheduler.Inspector == nil {
		return
	}
	snapshot, err := scheduler.service.List(ctx)
	if err != nil {
		return
	}
	for _, item := range snapshot.Requirements {
		if item.Workflow != nil {
			continue
		}
		legacyLoop, legacyErr := scheduler.service.NeedsLoopSettlement(ctx, item)
		if legacyErr != nil || (!item.IsActive() && !legacyLoop) || item.Status == requirements.StatusPaused {
			continue
		}
		if item.SessionID == "" {
			if item.Status == requirements.StatusQueued && item.AssignedAt > 0 && requirements.NowMillis(scheduler.clock)-item.AssignedAt > 60000 && !scheduler.service.ExecutionInFlight(item.ID) {
				note := "派发后没有可确认的执行会话，请核对原任务后恢复"
				scheduler.service.ApplyProgress(ctx, item.ID, requirements.ProgressUpdate{Kind: "dispatch.orphaned", Status: requirements.StatusBlocked, Note: note, LastError: note, CurrentAction: note})
			}
			continue
		}
		inspector := scheduler.Inspector
		if profileID := strings.TrimSpace(item.AssignedServerProfileID); profileID != "" {
			if scheduler.RemoteInspector == nil {
				continue
			}
			remote, remoteErr := scheduler.RemoteInspector(ctx, profileID)
			if remoteErr != nil {
				// A temporary target failure is not proof that the session died.
				continue
			}
			inspector = remote
		}
		state, snapErr := inspector.GetSnapshot(ctx, item.SessionID)
		if snapErr != nil || state == nil {
			continue
		}
		worker, ok := scheduler.dispatcher.(*WorkDispatcher)
		if !ok || scheduler.service.ExecutionInFlight(item.ID) {
			continue
		}
		if legacyLoop {
			// Historical completed/review states may lack a verified loop receipt. Only
			// replay the native verdict: no mirror rewrite, new subscription or turn.
			if item.TurnID != "" && state.State == "idle" && state.ActiveTurn == nil {
				if terminal, found := recordedTerminal(ctx, inspector, item, state); found && terminal.Type == "turn.completed" {
					if facts, err := recordedTurnFacts(ctx, inspector, state, item.TurnID); err == nil {
						scheduler.service.SettleLoopTurn(ctx, item.ID, item.SessionID, item.TurnID, facts.final, facts.hadWork, true)
					}
				}
			}
			continue
		}
		if worker.trace(item.SessionID) == nil {
			if err := worker.Restore(ctx, item); err != nil {
				continue
			}
		}
		if item.TurnID == "" || state.State != "idle" || state.ActiveTurn != nil {
			continue
		}
		// A trace is an observer, not proof that its callback committed the terminal update.
		// Retry reads on subsequent scans, including after transient replay/storage failures.
		terminal, found := recordedTerminal(ctx, inspector, item, state)
		if !found {
			continue
		}
		if trace := worker.trace(item.SessionID); trace != nil {
			facts, err := recordedTurnFacts(ctx, inspector, state, item.TurnID)
			if err == nil {
				worker.processEvent(item.ID, item.SessionID, terminal, trace.chat, &terminalReplay{steps: missingStepReports(item, state), facts: facts})
			}
		}
	}
	scheduler.mu.Lock()
	scheduler.lastReconcile = requirements.NowMillis(scheduler.clock)
	scheduler.mu.Unlock()
}

// recordedTerminal accepts only a persisted terminal event for the bound turn.
func recordedTerminal(ctx context.Context, inspector SessionInspector, item requirements.Requirement, state *chatruntime.Snapshot) (chatruntime.EventEnvelope, bool) {
	var terminal chatruntime.EventEnvelope
	matches := func(ev chatruntime.EventEnvelope) bool {
		return ev.SessionID == item.SessionID && ev.TurnID == item.TurnID &&
			(ev.Type == "turn.completed" || ev.Type == "turn.interrupted" || ev.Type == "turn.failed")
	}
	after := state.ThroughSeq - 128
	if after < 0 {
		after = 0
	}
	if reader, ok := inspector.(interface {
		ReadEvents(context.Context, string, int64) (*chatruntime.ReadEventsResult, error)
	}); ok {
		replay, err := reader.ReadEvents(ctx, item.SessionID, after)
		if err != nil {
			return terminal, false
		}
		if replay != nil {
			for i := len(replay.Events) - 1; i >= 0; i-- {
				if matches(replay.Events[i]) {
					return replay.Events[i], true
				}
			}
		}
	} else if remote, ok := inspector.(*RemoteChatSession); ok {
		// Read the same canonical SSE window without dispatching a command or creating a turn.
		read, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		remote.streamOnce(read, item.SessionID, after, func(ev chatruntime.EventEnvelope) {
			if matches(ev) {
				terminal = ev
				cancel()
			} else if ev.Seq >= state.ThroughSeq {
				cancel()
			}
		})
		if terminal.Type != "" {
			return terminal, true
		}
	}
	if failed := state.FailedTurn; failed != nil && failed.TurnID == item.TurnID {
		return chatruntime.EventEnvelope{Type: "turn.failed", SessionID: item.SessionID, TurnID: item.TurnID,
			Payload: map[string]any{"error": failed.Error}}, true
	}
	return terminal, false
}

// Rebuild missing step evidence from committed assistant reports for this turn.
// Existing outputs and completed steps survive a repeated reconciliation.
func missingStepReports(item requirements.Requirement, state *chatruntime.Snapshot) []requirements.ProgressUpdate {
	work := newWorkSteps(item.Steps)
	facts := make(map[int]requirements.ProgressUpdate)
	for _, entry := range state.Timeline {
		if entry.TurnID != item.TurnID || entry.Kind != "message" || entry.Status != "completed" || str(entry.Detail["role"]) != "assistant" || entry.Content == nil {
			continue
		}
		for _, u := range work.reports(*entry.Content) {
			previous := facts[u.StepIndex]
			if previous.StepStatus == "done" && u.StepStatus != "done" {
				continue
			}
			if u.OutputSummary == "" {
				u.OutputSummary = previous.OutputSummary
			}
			if u.InputSummary == "" {
				u.InputSummary = previous.InputSummary
			}
			facts[u.StepIndex] = u
		}
	}
	missing := make([]requirements.ProgressUpdate, 0, len(facts))
	for i, step := range item.Steps {
		fact, found := facts[i]
		if !found || (step.Status == "done" && fact.StepStatus != "done") {
			continue
		}
		if step.InputSummary != "" {
			fact.InputSummary = ""
		}
		if step.OutputSummary != "" && fact.StepStatus == step.Status {
			fact.OutputSummary = ""
		}
		if step.BlockedReason != "" {
			fact.BlockedReason = ""
		}
		if fact.StepStatus == step.Status && fact.InputSummary == "" && fact.OutputSummary == "" && fact.BlockedReason == "" &&
			!(fact.StepStatus == "done" && step.CompletedAt == 0) {
			continue
		}
		missing = append(missing, fact)
	}
	return missing
}

// WorkDispatcher 负责创建 chat 工作会话、派发执行任务并回收事件。
type WorkDispatcher struct {
	stageCredentials StageCredentials
	renewals         *stageRenewals

	Chat          ChatSessionPort
	Accounts      AccountCandidates
	MirrorClient  *MirrorClient
	RemoteChats   *RemoteChatFactory
	AIHomeDir     string
	HostHomeDir   string
	SelfBaseURL   func() string
	ManagementKey func() string
	OnProgress    func(requirementID string, update requirements.ProgressUpdate)
	// OnLoopTurnCompleted atomically settles loop turns before the ordinary completion path.
	// A verified continuation runs only after the old subscription has been removed.
	OnLoopTurnCompleted func(requirementID, sessionID, turnID, finalMessage string, hadWork, recovery bool) (bool, func())

	mu       sync.Mutex
	sessions map[string]*sessionTrace
}

// ChatSessionPort 是执行器需要的 chat 运行时子集。
type ChatSessionPort interface {
	CreateSession(ctx context.Context, in chatruntime.CreateSessionInput) (*chatruntime.Session, error)
	DispatchCommand(ctx context.Context, sessionID string, input map[string]any) (map[string]any, error)
	Subscribe(sessionID string, listener chatruntime.EventListener) (func(), error)
	GetSnapshot(ctx context.Context, sessionID string) (*chatruntime.Snapshot, error)
}

// AccountCandidates 是账号路由候选读取端口。
type AccountCandidates interface {
	GetAccountOverview(context.Context, accountcore.AccountRef) (accountapp.AccountOverview, error)
	LoadRoutingCandidates(ctx context.Context, providerID string, modelID runtimecore.ModelID) (*accountapp.RoutingCandidates, error)
}

// NewWorkDispatcher 创建执行器。
func NewWorkDispatcher(chat ChatSessionPort, accounts AccountCandidates, aiHomeDir, hostHomeDir string, selfBaseURL func() string, managementKey func() string, onProgress func(string, requirements.ProgressUpdate)) *WorkDispatcher {
	return &WorkDispatcher{
		Chat:          chat,
		Accounts:      accounts,
		AIHomeDir:     strings.TrimSpace(aiHomeDir),
		HostHomeDir:   strings.TrimSpace(hostHomeDir),
		SelfBaseURL:   selfBaseURL,
		ManagementKey: managementKey,
		OnProgress:    onProgress,
		sessions:      map[string]*sessionTrace{},
	}
}

// Start 创建会话并投递需求任务。
func (dispatcher *WorkDispatcher) Start(ctx context.Context, request requirements.WorkRequest) (requirements.WorkHandle, error) {
	if dispatcher == nil || dispatcher.Chat == nil {
		return requirements.WorkHandle{}, fmt.Errorf("chat_runtime_not_ready")
	}
	provider := strings.TrimSpace(request.Provider)
	if provider == "" {
		return requirements.WorkHandle{}, fmt.Errorf("work_provider_required")
	}
	model := strings.TrimSpace(request.Model)
	if model == "" {
		return requirements.WorkHandle{}, fmt.Errorf("work_model_required")
	}
	effort := strings.ToLower(strings.TrimSpace(request.Effort))
	chat := dispatcher.Chat
	var remoteSession *RemoteChatSession
	serverProfileID := strings.TrimSpace(request.ServerProfileID)
	serverLabel := ""
	if serverProfileID != "" {
		if dispatcher.RemoteChats == nil {
			return requirements.WorkHandle{}, fmt.Errorf("remote_chat_unavailable")
		}
		resolved, resolveErr := dispatcher.RemoteChats.For(ctx, serverProfileID)
		if resolveErr != nil {
			return requirements.WorkHandle{}, fmt.Errorf("解析执行 Server 失败: %w", resolveErr)
		}
		remoteSession = resolved
		chat = resolved
		serverLabel = resolved.Profile().Label
	}
	accountRef := strings.TrimSpace(request.AccountRef)
	// Codex Work 在没有显式指定账号时默认走网关池化：原生 CLI 需要账号自己的
	// bearer，而网关账号通常只有 AIH 凭据；网关模式仍在本机执行工具，请求经
	// Server 的 /v1/responses 选号，不把 401 暴露给需求执行。
	if accountRef == "" && strings.EqualFold(provider, "codex") {
		accountRef = chatruntime.GatewayRuntimeScope
	}
	if accountRef == "" {
		var resolved string
		var err error
		if remoteSession != nil {
			resolved, err = remoteSession.ResolveAccount(ctx, provider, model)
		} else {
			resolved, err = dispatcher.resolveAccount(ctx, provider, model)
		}
		if err != nil {
			return requirements.WorkHandle{}, err
		}
		accountRef = resolved
	}
	policy := map[string]any{
		"title":           request.Title,
		"model":           model,
		"reasoningEffort": effort,
		"approvalMode":    requirementExecutionApprovalMode,
	}
	if request.ServiceTier != "" {
		policy["serviceTier"] = request.ServiceTier
	}
	if request.Orchestration != nil {
		normalized := request.Orchestration.Normalized()
		if raw, err := json.Marshal(normalized); err == nil {
			var frozen map[string]any
			if json.Unmarshal(raw, &frozen) == nil && len(frozen) > 0 {
				policy["requirementOrchestration"] = frozen
			}
		}
		if normalized.Mode == requirements.OrchestrationModeInheritCodex && strings.TrimSpace(dispatcher.AIHomeDir) != "" {
			if store, err := codexagents.NewStore(dispatcher.AIHomeDir); err == nil {
				if globalCfg, err := store.Global(ctx); err == nil {
					drive := normalized.DriveMode
					if drive == "" {
						drive = string(globalCfg.DefaultDriveMode)
					}
					mode := codexagents.DriveModeAIHServer
					if drive == string(codexagents.DriveModeOAuth) {
						mode = codexagents.DriveModeOAuth
					}
					if rawProf, err := json.Marshal(globalCfg.Profiles.ProfileFor(mode)); err == nil {
						var reqProf requirements.OrchestrationProfile
						if json.Unmarshal(rawProf, &reqProf) == nil {
							if block := requirements.FormatOrchestrationPrompt(requirements.OrchestrationModeInheritCodex, string(mode), reqProf); block != "" {
								request.Prompt += block
							}
						}
					}
				}
			}
		}
	}
	if strings.TrimSpace(request.WorkspacePath) == "" {
		return requirements.WorkHandle{}, fmt.Errorf("work_workspace_path_required")
	}
	projectPath := strings.TrimSpace(request.WorkspacePath)
	mirrorID := ""
	mirrorWorkspaceID := ""
	remoteMirrorID := ""
	remoteMirrorWorkspaceID := ""
	if remoteSession != nil && strings.EqualFold(strings.TrimSpace(request.WorkspaceKind), requirements.WorkspaceKindConnector) {
		workspaceID := connectorWorkspaceIDFromPath(projectPath)
		if workspaceID == "" {
			return requirements.WorkHandle{}, fmt.Errorf("connector_workspace_id_missing")
		}
		mirror, mirrorErr := remoteSession.StartMirror(ctx, workspaceID)
		if mirrorErr != nil {
			return requirements.WorkHandle{}, fmt.Errorf("准备目标 Server 工作区镜像失败: %w", mirrorErr)
		}
		projectPath = mirror.Path
		remoteMirrorID = mirror.ID
		remoteMirrorWorkspaceID = workspaceID
	}
	if remoteSession == nil {
		if workspaceID := workspaceconnector.WorkspaceIDFromShadowPath(dispatcher.AIHomeDir, projectPath); workspaceID != "" {
			if dispatcher.MirrorClient == nil {
				return requirements.WorkHandle{}, fmt.Errorf("connector_workspace_mirror_unavailable")
			}
			mirror, mirrorErr := dispatcher.MirrorClient.Start(ctx, workspaceID)
			if mirrorErr != nil {
				return requirements.WorkHandle{}, fmt.Errorf("准备本地工作区镜像失败: %w", mirrorErr)
			}
			projectPath = mirror.Path
			mirrorID = mirror.ID
			mirrorWorkspaceID = workspaceID
		}
	}
	if mirrorID != "" {
		policy["requirementMirror"] = map[string]any{"workspaceId": mirrorWorkspaceID, "id": mirrorID}
	}
	if remoteMirrorID != "" {
		policy["requirementMirror"] = map[string]any{"workspaceId": remoteMirrorWorkspaceID, "id": remoteMirrorID}
	}
	session, err := chat.CreateSession(ctx, chatruntime.CreateSessionInput{
		Provider:            provider,
		ExecutionAccountRef: accountRef,
		ProjectPath:         projectPath,
		Policy:              policy,
	})
	if err != nil {
		if mirrorID != "" {
			_ = dispatcher.MirrorClient.Remove(context.WithoutCancel(ctx), mirrorWorkspaceID, mirrorID)
		}
		if remoteMirrorID != "" && remoteSession != nil {
			_ = remoteSession.RemoveMirror(context.WithoutCancel(ctx), remoteMirrorWorkspaceID, remoteMirrorID)
		}
		return requirements.WorkHandle{}, fmt.Errorf("创建执行会话失败: %w", err)
	}
	// 先登记 trace 再订阅：订阅回调可能在 Subscribe 返回前就投递事件。
	trace := &sessionTrace{requirementID: request.RequirementID, chat: chat, steps: newWorkSteps(request.Steps), mirrorID: mirrorID, mirrorWSID: mirrorWorkspaceID,
		remoteMirrorID: remoteMirrorID, remoteMirrorWS: remoteMirrorWorkspaceID}
	if err := dispatcher.watch(session.SessionID, trace); err != nil {
		if mirrorID != "" {
			_ = dispatcher.MirrorClient.Remove(context.WithoutCancel(ctx), mirrorWorkspaceID, mirrorID)
		}
		if remoteMirrorID != "" {
			_ = remoteSession.RemoveMirror(context.WithoutCancel(ctx), remoteMirrorWorkspaceID, remoteMirrorID)
		}
		return requirements.WorkHandle{}, err
	}
	// 目标/循环模式先写入会话目标，模型在每轮都能看到完成标准。
	if request.Mode == requirements.ModeGoal || request.Mode == requirements.ModeLoop {
		_, _ = chat.DispatchCommand(ctx, session.SessionID, map[string]any{
			"commandId": request.RequirementID + ":goal",
			"type":      "session.goal.set",
			"payload":   map[string]any{"objective": request.GoalObjective},
		})
	}
	if _, directErr := chat.DispatchCommand(ctx, session.SessionID, map[string]any{
		"commandId": request.RequirementID + ":turn:" + fmt.Sprintf("%d", time.Now().UnixNano()),
		"type":      "turn.submit",
		"payload":   turnPayload(request.Prompt, model, effort, request.ServiceTier),
	}); directErr != nil {
		dispatcher.unwatch(session.SessionID, trace)
		if mirrorID != "" {
			_ = dispatcher.MirrorClient.Remove(context.WithoutCancel(ctx), mirrorWorkspaceID, mirrorID)
		}
		if remoteMirrorID != "" && remoteSession != nil {
			_ = remoteSession.RemoveMirror(context.WithoutCancel(ctx), remoteMirrorWorkspaceID, remoteMirrorID)
		}
		return requirements.WorkHandle{}, fmt.Errorf("派发执行任务失败: %w", directErr)
	}
	execution := requirements.ExecutionNative
	if accountRef == chatruntime.GatewayRuntimeScope {
		execution = requirements.ExecutionGateway
	}
	return requirements.WorkHandle{
		SessionID: session.SessionID,
		Assignment: requirements.WorkAssignment{
			Provider: provider, Harness: provider, Execution: execution,
			ServerProfileID: serverProfileID, ServerLabel: serverLabel,
			AccountRef: accountRef, Model: model, Effort: effort, ServiceTier: request.ServiceTier,
		},
	}, nil
}

func connectorWorkspaceIDFromPath(projectPath string) string {
	base := strings.TrimSpace(filepath.Base(strings.TrimRight(strings.TrimSpace(projectPath), `\/`)))
	if strings.HasPrefix(base, "wc-") && len(base) > 3 {
		return base
	}
	return ""
}

func (dispatcher *WorkDispatcher) resolveAccount(ctx context.Context, provider, model string) (string, error) {
	if dispatcher.Accounts == nil {
		return "", fmt.Errorf("没有可用的账号路由")
	}
	modelID, err := runtimecore.NewModelID(model)
	if err != nil {
		return "", fmt.Errorf("模型标识无效: %w", err)
	}
	candidates, err := dispatcher.Accounts.LoadRoutingCandidates(ctx, provider, modelID)
	if err != nil {
		return "", fmt.Errorf("读取账号候选失败: %w", err)
	}
	if candidates == nil || candidates.Len() == 0 {
		return "", fmt.Errorf("%s 没有支持模型 %s 的可用账号", provider, model)
	}
	account, ok := candidates.At(0)
	if !ok {
		return "", fmt.Errorf("%s 没有支持模型 %s 的可用账号", provider, model)
	}
	return account.Ref().String(), nil
}

func (dispatcher *WorkDispatcher) handleEvent(requirementID, sessionID string, event chatruntime.EventEnvelope, chat ChatSessionPort) {
	dispatcher.processEvent(requirementID, sessionID, event, chat, nil)
}

// A non-nil recovery slice is supplied only after an idle snapshot and durable turn identity agree.
func (dispatcher *WorkDispatcher) processEvent(requirementID, sessionID string, event chatruntime.EventEnvelope, chat ChatSessionPort, recovery *terminalReplay) {
	if dispatcher.OnProgress == nil || event.SessionID != sessionID {
		return
	}
	trace := dispatcher.trace(sessionID)
	if trace == nil {
		return
	}
	trace.events.Lock()
	defer trace.events.Unlock()
	if dispatcher.trace(sessionID) != trace {
		return
	}
	trace.mu.Lock()
	if recovery != nil {
		if trace.paused || trace.pausing || trace.turnID != event.TurnID || (trace.terminal != "" && trace.terminal != event.Type) {
			trace.mu.Unlock()
			return
		}
		trace.terminal = event.Type
	} else if !trace.accept(event) {
		trace.mu.Unlock()
		return
	}
	var updates []requirements.ProgressUpdate
	if recovery != nil {
		updates = recovery.steps
	}
	switch event.Type {
	case "turn.started":
		updates = append(updates, requirements.ProgressUpdate{Status: requirements.StatusRunning, Note: "AI 开始执行"})
	case "timeline.item.started", "timeline.item.updated", "timeline.item.completed":
		var work bool
		updates, work = trace.steps.timeline(event)
		if work {
			trace.work++
		}
	case "interaction.requested":
		note := "等待用户输入或审批"
		u := requirements.ProgressUpdate{Kind: event.Type, Status: requirements.StatusWaiting, Note: note, CurrentAction: note, StepIndex: trace.steps.active}
		if u.StepIndex >= 0 {
			u.StepStatus = "blocked"
			u.BlockedReason = note
		}
		updates = append(updates, u)
	case "interaction.resolved":
		u := requirements.ProgressUpdate{Kind: event.Type, Status: requirements.StatusRunning, Note: "已收到用户输入", StepIndex: trace.steps.active}
		if u.StepIndex >= 0 {
			u.StepStatus = "running"
			u.CurrentAction = trace.steps.steps[u.StepIndex].Text
		}
		updates = append(updates, u)
	}
	hadWork := trace.work > 0
	restored := trace.restored
	mirrorID, mirrorWorkspaceID := trace.mirrorID, trace.mirrorWSID
	remoteMirrorID, remoteMirrorWorkspaceID := trace.remoteMirrorID, trace.remoteMirrorWS
	active := trace.steps.active
	paused := trace.pausing && event.Type == "turn.interrupted"
	if paused {
		trace.paused = true
	}
	trace.mu.Unlock()
	var afterTerminal func()
	if !paused && (event.Type == "turn.completed" || event.Type == "turn.failed" || event.Type == "turn.interrupted") {
		defer func() {
			dispatcher.unwatch(sessionID, trace)
			if afterTerminal != nil {
				go afterTerminal()
			}
		}()
	}
	emit := func(update requirements.ProgressUpdate) {
		if update.Actor == "" {
			update.Actor = "runtime"
		}
		if update.Kind == "" && update.StepStatus == "" {
			update.Kind = event.Type
		}
		update.TurnID = event.TurnID
		update.SessionID = sessionID
		sanitizeProgress(&update)
		dispatcher.OnProgress(requirementID, update)
	}
	for _, u := range updates {
		emit(u)
	}
	switch event.Type {
	case "turn.completed":
		var facts turnFacts
		var factsErr error
		if recovery != nil {
			facts = recovery.facts
		} else {
			facts, factsErr = liveTurnFacts(chat, sessionID, event.TurnID)
		}
		finalMessage := facts.final
		// Some providers finish the assistant item during terminal settlement. Read its committed report before advancing the card.
		trace.mu.Lock()
		var reports []requirements.ProgressUpdate
		if recovery == nil {
			reports = trace.steps.reports(finalMessage)
		}
		trace.mu.Unlock()
		for _, report := range reports {
			emit(report)
		}
		synced := false
		if remoteMirrorID != "" {
			emit(requirements.ProgressUpdate{Kind: "workspace.sync.started", Status: requirements.StatusRunning, Progress: 90, Note: "正在把目标 Server 的改动同步回本地工作区"})
			remote, ok := chat.(*RemoteChatSession)
			if !ok {
				message := "目标 Server 镜像通道不可用"
				emit(requirements.ProgressUpdate{Kind: "workspace.sync.failed", Status: requirements.StatusBlocked, Progress: 90, Note: message, LastError: message})
				return
			}
			syncResult, syncErr := syncRemoteMirror(remote, remoteMirrorWorkspaceID, remoteMirrorID)
			if syncErr != nil {
				message := "同步目标 Server 工作区失败: " + syncErr.Error()
				emit(requirements.ProgressUpdate{Kind: "workspace.sync.failed", Status: requirements.StatusBlocked, Progress: 90, Note: message, LastError: message})
				return
			}
			if syncResult.Conflicts > 0 || syncResult.Errors > 0 {
				message := fmt.Sprintf("改动未完全同步：写回 %d，删除 %d，冲突 %d，失败 %d", syncResult.Written, syncResult.Deleted, syncResult.Conflicts, syncResult.Errors)
				if len(syncResult.Messages) > 0 {
					message += "；" + strings.Join(syncResult.Messages, "；")
				}
				emit(requirements.ProgressUpdate{Kind: "workspace.sync.failed", Status: requirements.StatusBlocked, Progress: 90, Note: message, LastError: message})
				return
			}
			synced = true
		} else if mirrorID != "" {
			emit(requirements.ProgressUpdate{Kind: "workspace.sync.started", Status: requirements.StatusRunning, Progress: 90, Note: "正在把改动同步回本地工作区"})
			syncResult, syncErr := dispatcher.syncMirror(mirrorWorkspaceID, mirrorID)
			if syncErr != nil {
				message := "同步到本地工作区失败: " + syncErr.Error()
				emit(requirements.ProgressUpdate{Kind: "workspace.sync.failed", Status: requirements.StatusBlocked, Progress: 90, Note: message, LastError: message})
				return
			}
			if syncResult.Conflicts > 0 || syncResult.Errors > 0 {
				message := fmt.Sprintf("改动未完全同步：写回 %d，删除 %d，冲突 %d，失败 %d", syncResult.Written, syncResult.Deleted, syncResult.Conflicts, syncResult.Errors)
				if len(syncResult.Messages) > 0 {
					message += "；" + strings.Join(syncResult.Messages, "；")
				}
				emit(requirements.ProgressUpdate{Kind: "workspace.sync.failed", Status: requirements.StatusBlocked, Progress: 90, Note: message, LastError: message})
				return
			}
			synced = true
		}
		note := "执行完成，等待进入 Review"
		if synced {
			note = "执行完成，改动已同步到本地工作区"
		}
		if factsErr == nil && dispatcher.OnLoopTurnCompleted != nil {
			handled, resume := dispatcher.OnLoopTurnCompleted(requirementID, sessionID, event.TurnID, finalMessage, hadWork || facts.hadWork, recovery != nil || restored)
			if handled {
				afterTerminal = resume
				return
			}
		}
		// ApplyProgress rejects ordinary completion for loop cards. A transient
		// evidence read can therefore be retried by terminal reconciliation.
		emit(requirements.ProgressUpdate{Status: requirements.StatusCompleted, Progress: 92, Note: note})
	case "turn.failed":
		failure, _ := event.Payload["error"].(map[string]any)
		message := ""
		for _, candidate := range []any{failure["message"], event.Payload["message"], event.Payload["error"], failure["code"]} {
			if value, ok := candidate.(string); ok && strings.TrimSpace(value) != "" {
				message = strings.TrimSpace(value)
				break
			}
		}
		if message == "" {
			message = "执行失败"
		}
		u := requirements.ProgressUpdate{Kind: event.Type, Status: requirements.StatusBlocked, Note: message, LastError: message, BlockedReason: message, StepIndex: active}
		if active >= 0 {
			u.StepStatus = "blocked"
		}
		emit(u)
	case "turn.interrupted":
		status := requirements.StatusBlocked
		note := "原执行轮次已中断，等待确认后继续"
		if paused {
			status = requirements.StatusPaused
			note = "已暂停，等待继续"
		}
		emit(requirements.ProgressUpdate{Status: status, Progress: 0, Note: note})
	}
}

func syncRemoteMirror(remote *RemoteChatSession, workspaceID, mirrorID string) (MirrorSyncResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return remote.SyncMirror(ctx, workspaceID, mirrorID)
}

func (dispatcher *WorkDispatcher) syncMirror(workspaceID, mirrorID string) (MirrorSyncResult, error) {
	if dispatcher == nil || dispatcher.MirrorClient == nil {
		return MirrorSyncResult{}, fmt.Errorf("workspace_mirror_client_unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return dispatcher.MirrorClient.Sync(ctx, workspaceID, mirrorID)
}

// TryPause excludes RunOnce without waiting behind an active dispatch.
func (scheduler *Scheduler) TryPause() (resume func(), ok bool) {
	if !scheduler.runMu.TryLock() {
		return nil, false
	}
	return scheduler.runMu.Unlock, true
}

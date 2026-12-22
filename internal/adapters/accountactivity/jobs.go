package accountactivity

// 账号活动的异步执行器：WebUI 领取请求只负责「开始」，真正的签到 / 领套餐在后台
// 队列里跑。与 lib/server/account-activity-job-manager.js 同语义，状态落在 Go 进程内。
//
// 为什么必须是后台任务：ZCode 每个账号要过一次无痕验证码（约 10–20s），账号一多，
// 一个同步 HTTP 请求会轻易越过浏览器 / 代理超时；即使没超时，页面也只能干等。
//
// 队列是**全局串行**的（一个 worker）：验证码会启动本机 Chrome，账号出口也可能共用，
// 并发只会自造 429。同一个 (actionId + providers + 参数指纹) 正在跑时复用现有任务，
// 避免用户连点造成同一批账号重复领取。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 任务状态。
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobPartial   = "partial"
	JobFailed    = "failed"
)

// JobRetention 是终态任务的保留时间（页面晚到的事件仍可读）。
const JobRetention = 30 * time.Minute

// MaxQueuedJobs 是排队上限：超过就明确拒绝，而不是让内存无界增长。
const MaxQueuedJobs = 64

// Target 是一次领取的目标账号；Missing 表示请求里点名了但账号不存在。
type Target struct {
	Provider   string
	AccountRef string
	Missing    bool
}

// TargetGroup 是一段按同一方式执行的账号目标。
//
// BatchSize>1 时由 ExecuteBatch 按块执行；否则逐账号执行。目标必须互不重复。
type TargetGroup struct {
	Targets   []Target
	BatchSize int
}

// BatchExecuteFunc 执行一段账号并返回与 targets 一一对应的结果。
type BatchExecuteFunc func(ctx context.Context, targets []Target) []map[string]any

// ExecuteFunc 执行单个目标并返回结构化结果。
type ExecuteFunc func(ctx context.Context, target Target) map[string]any

// Progress 是任务进度。
type Progress struct {
	Total             int
	Completed         int
	CurrentProvider   string
	CurrentAccountRef string
}

// Job 是一个领取任务。
type Job struct {
	ID           string
	Providers    []string
	ActionID     string
	ActionLabel  string
	Params       map[string]any
	Status       string
	Phase        string
	Progress     Progress
	Results      []map[string]any
	Summary      *Summary
	Error        string
	ErrorCode    string
	ErrorSummary string
	Failures     *Failures
	CreatedAt    int64
	UpdatedAt    int64
	FinishedAt   int64

	targetKey string
	targets   []Target
	groups    []TargetGroup
	execute   ExecuteFunc
	batch     BatchExecuteFunc
	onSettled func(*Job)
}

// JobView 是任务的线上形状（字段名与 Node serializeJob 逐字一致）。
type JobView struct {
	ID           string           `json:"id"`
	Providers    []string         `json:"providers"`
	ActionID     string           `json:"actionId"`
	ActionLabel  string           `json:"actionLabel"`
	Params       map[string]any   `json:"params"`
	Status       string           `json:"status"`
	Phase        string           `json:"phase"`
	Progress     ProgressView     `json:"progress"`
	Results      []map[string]any `json:"results"`
	Summary      *Summary         `json:"summary"`
	Error        string           `json:"error"`
	ErrorCode    string           `json:"errorCode"`
	ErrorSummary string           `json:"errorSummary"`
	Failures     *Failures        `json:"failures"`
	CreatedAt    int64            `json:"createdAt"`
	UpdatedAt    int64            `json:"updatedAt"`
	FinishedAt   *int64           `json:"finishedAt"`
}

// ProgressView 是进度的线上形状。
type ProgressView struct {
	Total             int    `json:"total"`
	Completed         int    `json:"completed"`
	Percent           int    `json:"percent"`
	CurrentProvider   string `json:"currentProvider"`
	CurrentAccountRef string `json:"currentAccountRef"`
}

// IsTerminalStatus 判断任务是否已经结束。
func IsTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case JobSucceeded, JobPartial, JobFailed:
		return true
	default:
		return false
	}
}

// View 返回可序列化的任务快照。
func (job *Job) View() JobView {
	if job == nil {
		return JobView{}
	}
	total := job.Progress.Total
	completed := job.Progress.Completed
	if completed > total {
		completed = total
	}
	percent := 0
	if total > 0 {
		percent = int(float64(completed)/float64(total)*100 + 0.5)
	}
	view := JobView{
		ID:           job.ID,
		Providers:    append([]string(nil), job.Providers...),
		ActionID:     job.ActionID,
		ActionLabel:  job.ActionLabel,
		Params:       copyParams(job.Params),
		Status:       job.Status,
		Phase:        job.Phase,
		Progress:     ProgressView{Total: total, Completed: completed, Percent: percent, CurrentProvider: job.Progress.CurrentProvider, CurrentAccountRef: job.Progress.CurrentAccountRef},
		Results:      append([]map[string]any{}, job.Results...),
		Summary:      job.Summary,
		Error:        job.Error,
		ErrorCode:    job.ErrorCode,
		ErrorSummary: job.ErrorSummary,
		Failures:     job.Failures,
		CreatedAt:    job.CreatedAt,
		UpdatedAt:    job.UpdatedAt,
	}
	if job.FinishedAt > 0 {
		finished := job.FinishedAt
		view.FinishedAt = &finished
	}
	return view
}

// StartRequest 是开始任务的输入。
type StartRequest struct {
	Providers   []string
	ActionID    string
	ActionLabel string
	Params      map[string]any
	Targets     []Target
	// Groups 为空时等价于一个逐账号执行的目标组。
	Groups []TargetGroup
	// Execute 与 ExecuteBatch 分别对应逐账号与批量执行；批量组必须在 ExecuteBatch 非空时启用。
	Execute      ExecuteFunc
	ExecuteBatch BatchExecuteFunc
	// OnSettled 在任务结算后调用，用来释放跨路径运行权。
	OnSettled func(*Job)
}

// StartResult 是开始任务的结果。
type StartResult struct {
	AlreadyRunning bool
	Job            JobView
}

// JobManager 是进程内的任务队列。
type JobManager struct {
	mu        sync.Mutex
	jobs      map[string]*Job
	queue     chan *Job
	retention time.Duration
	now       func() time.Time
	onChanged func(JobView)
	startOnce sync.Once
}

// NewJobManager 创建任务队列。
func NewJobManager(now func() time.Time, onChanged func(JobView)) *JobManager {
	if now == nil {
		now = time.Now
	}
	return &JobManager{
		jobs:      map[string]*Job{},
		queue:     make(chan *Job, MaxQueuedJobs),
		retention: JobRetention,
		now:       now,
		onChanged: onChanged,
	}
}

func (manager *JobManager) change(job JobView) {
	if manager.onChanged == nil {
		return
	}
	defer func() { _ = recover() }()
	manager.onChanged(job)
}

// Start 入队一个任务；同一目标键存在未结束任务时复用。
func (manager *JobManager) Start(request StartRequest) (StartResult, string) {
	providers := normalizeProviders(request.Providers)
	actionID := strings.ToLower(strings.TrimSpace(request.ActionID))
	groups := request.Groups
	if len(groups) == 0 && len(request.Targets) > 0 {
		groups = []TargetGroup{{Targets: append([]Target(nil), request.Targets...)}}
	}
	total := 0
	for _, group := range groups {
		total += len(group.Targets)
	}
	if len(providers) == 0 || actionID == "" || total == 0 {
		return StartResult{}, "activity_selection_empty"
	}
	params := copyParams(request.Params)
	targetKey := targetKeyOf(actionID, providers, params)
	manager.prune()
	manager.mu.Lock()
	for _, job := range manager.jobs {
		if IsTerminalStatus(job.Status) {
			continue
		}
		if job.targetKey == targetKey {
			view := job.View()
			manager.mu.Unlock()
			return StartResult{AlreadyRunning: true, Job: view}, ""
		}
	}
	timestamp := manager.now().UnixMilli()
	job := &Job{
		ID:          "activity-job-" + newJobID(),
		Providers:   providers,
		ActionID:    actionID,
		ActionLabel: request.ActionLabel,
		Params:      params,
		Status:      JobQueued,
		Phase:       JobQueued,
		Progress:    Progress{Total: total},
		Results:     []map[string]any{},
		CreatedAt:   timestamp,
		UpdatedAt:   timestamp,
		targetKey:   targetKey,
		targets:     append([]Target(nil), request.Targets...),
		groups:      append([]TargetGroup(nil), groups...),
		execute:     request.Execute,
		batch:       request.ExecuteBatch,
		onSettled:   request.OnSettled,
	}
	if job.ActionLabel == "" {
		job.ActionLabel = actionID
	}
	manager.jobs[job.ID] = job
	view := job.View()
	manager.mu.Unlock()

	select {
	case manager.queue <- job:
	default:
		manager.mu.Lock()
		delete(manager.jobs, job.ID)
		manager.mu.Unlock()
		return StartResult{}, "activity_queue_full"
	}
	manager.change(view)
	manager.startOnce.Do(func() { go manager.work() })
	return StartResult{Job: view}, ""
}

// Get 读取任务快照。
func (manager *JobManager) Get(jobID string) (JobView, bool) {
	manager.prune()
	manager.mu.Lock()
	defer manager.mu.Unlock()
	job := manager.jobs[strings.TrimSpace(jobID)]
	if job == nil {
		return JobView{}, false
	}
	return job.View(), true
}

// ListActive 返回未结束任务（按创建时间升序）。
func (manager *JobManager) ListActive() []JobView {
	manager.prune()
	manager.mu.Lock()
	defer manager.mu.Unlock()
	views := make([]JobView, 0, len(manager.jobs))
	for _, job := range manager.jobs {
		if IsTerminalStatus(job.Status) {
			continue
		}
		views = append(views, job.View())
	}
	sort.Slice(views, func(left, right int) bool {
		if views[left].CreatedAt != views[right].CreatedAt {
			return views[left].CreatedAt < views[right].CreatedAt
		}
		return views[left].ID < views[right].ID
	})
	return views
}

func (manager *JobManager) prune() {
	cutoff := manager.now().Add(-manager.retention).UnixMilli()
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for id, job := range manager.jobs {
		if !IsTerminalStatus(job.Status) || job.FinishedAt > cutoff {
			continue
		}
		delete(manager.jobs, id)
	}
}

func (manager *JobManager) work() {
	for job := range manager.queue {
		manager.run(job)
	}
}

func (manager *JobManager) run(job *Job) {
	manager.mu.Lock()
	job.Status = JobRunning
	job.Phase = "claiming"
	job.UpdatedAt = manager.now().UnixMilli()
	view := job.View()
	manager.mu.Unlock()
	manager.change(view)

	defer func() {
		manager.mu.Lock()
		job.Progress.CurrentProvider = ""
		job.Progress.CurrentAccountRef = ""
		job.UpdatedAt = manager.now().UnixMilli()
		job.FinishedAt = job.UpdatedAt
		job.execute = nil
		job.batch = nil
		job.targets = nil
		job.groups = nil
		settled := job.onSettled
		job.onSettled = nil
		resultView := job.View()
		manager.mu.Unlock()
		manager.change(resultView)
		if settled != nil {
			func() {
				defer func() { _ = recover() }()
				settled(job)
			}()
		}
	}()

	executed := make([]map[string]any, 0, job.Progress.Total)
	for _, group := range job.groups {
		if group.BatchSize > 1 && job.batch != nil {
			manager.runBatchGroup(job, group, &executed)
			continue
		}
		for _, target := range group.Targets {
			manager.runSingleTarget(job, target, &executed)
		}
	}

	summary := Summarize(executed)
	manager.mu.Lock()
	job.Summary = &summary
	failures := summary.Failures
	job.Failures = &failures
	job.ErrorSummary = summary.ErrorSummary
	job.ErrorCode = DominantErrorCode(summary)
	switch {
	case summary.Failed == 0:
		job.Status = JobSucceeded
		job.Phase = "completed"
	case summary.Failed < summary.Accounts:
		job.Status = JobPartial
		job.Phase = "completed"
	default:
		job.Status = JobFailed
		job.Phase = "failed"
		job.Error = "all_accounts_failed"
	}
	job.UpdatedAt = manager.now().UnixMilli()
	summaryView := job.View()
	manager.mu.Unlock()
	manager.change(summaryView)
}

func (manager *JobManager) runSingleTarget(job *Job, target Target, executed *[]map[string]any) {
	manager.markProgress(job, target)
	manager.appendResult(job, executed, manager.executeTarget(job, target))
}

// runBatchGroup 按 BatchSize 切块调用批量执行器；块内账号由插件一次处理。
func (manager *JobManager) runBatchGroup(job *Job, group TargetGroup, executed *[]map[string]any) {
	size := group.BatchSize
	if size < 1 {
		size = 1
	}
	for start := 0; start < len(group.Targets); start += size {
		end := start + size
		if end > len(group.Targets) {
			end = len(group.Targets)
		}
		chunk := group.Targets[start:end]
		manager.markProgress(job, chunk[0])
		for _, result := range manager.executeBatch(job, chunk) {
			manager.appendResult(job, executed, result)
		}
	}
}

func (manager *JobManager) markProgress(job *Job, target Target) {
	manager.mu.Lock()
	job.Progress.CurrentProvider = target.Provider
	job.Progress.CurrentAccountRef = target.AccountRef
	job.UpdatedAt = manager.now().UnixMilli()
	progressView := job.View()
	manager.mu.Unlock()
	manager.change(progressView)
}

func (manager *JobManager) appendResult(job *Job, executed *[]map[string]any, result map[string]any) {
	errorCode := ErrorCodeOf(result)
	if errorCode != "" {
		result["errorCode"] = errorCode
	}
	*executed = append(*executed, result)

	manager.mu.Lock()
	job.Results = append(job.Results, result)
	job.Progress.Completed++
	job.UpdatedAt = manager.now().UnixMilli()
	stepView := job.View()
	manager.mu.Unlock()
	manager.change(stepView)
}

// executeBatch 调用批量执行器并按 chunk 顺序对齐结果；缺项一律计为失败。
func (manager *JobManager) executeBatch(job *Job, chunk []Target) (results []map[string]any) {
	executeBatch := job.batch
	if executeBatch == nil {
		for _, target := range chunk {
			results = append(results, manager.executeTarget(job, target))
		}
		return results
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			results = make([]map[string]any, 0, len(chunk))
			for _, target := range chunk {
				results = append(results, failureResult(target, job.ActionID, "activity_failed:panic"))
			}
		}
	}()
	produced := executeBatch(context.Background(), chunk)
	results = make([]map[string]any, 0, len(chunk))
	for index, target := range chunk {
		var item map[string]any
		if index < len(produced) {
			item = produced[index]
		}
		if item == nil {
			item = failureResult(target, job.ActionID, "activity_batch_result_missing")
		}
		normalized := normalizeResult(target, job.ActionID, item)
		// 批量结果按请求顺序对齐；身份始终以目标为准，插件不能改写。
		normalized["provider"] = target.Provider
		normalized["accountRef"] = target.AccountRef
		results = append(results, normalized)
	}
	return results
}

func (manager *JobManager) executeTarget(job *Job, target Target) (result map[string]any) {
	execute := job.execute
	if execute == nil {
		return failureResult(target, job.ActionID, "activity_empty_result")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			result = failureResult(target, job.ActionID, "activity_failed:panic")
		}
	}()
	produced := execute(context.Background(), target)
	return normalizeResult(target, job.ActionID, produced)
}

func failureResult(target Target, actionID string, code string) map[string]any {
	return map[string]any{
		"provider":   target.Provider,
		"accountRef": target.AccountRef,
		"actionId":   actionID,
		"status":     StatusError,
		"error":      code,
	}
}

func normalizeResult(target Target, actionID string, produced map[string]any) map[string]any {
	if produced == nil {
		return failureResult(target, actionID, "activity_empty_result")
	}
	result := produced
	if strings.TrimSpace(textOf(result["provider"])) == "" {
		result["provider"] = target.Provider
	}
	if strings.TrimSpace(textOf(result["accountRef"])) == "" {
		result["accountRef"] = target.AccountRef
	}
	if strings.TrimSpace(textOf(result["actionId"])) == "" {
		result["actionId"] = actionID
	}
	if strings.TrimSpace(textOf(result["status"])) == "" {
		result["status"] = StatusError
		result["error"] = "activity_empty_result"
	}
	return result
}

func normalizeProviders(providers []string) []string {
	seen := map[string]struct{}{}
	normalized := make([]string, 0, len(providers))
	for _, provider := range providers {
		key := strings.ToLower(strings.TrimSpace(provider))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, key)
	}
	sort.Strings(normalized)
	return normalized
}

func targetKeyOf(actionID string, providers []string, params map[string]any) string {
	fingerprint := StableFingerprint(params)
	key := actionID + ":" + strings.Join(providers, ",")
	if fingerprint == "" {
		return key
	}
	return key + "#" + fingerprint
}

func copyParams(params map[string]any) map[string]any {
	if len(params) == 0 {
		return map[string]any{}
	}
	copied := make(map[string]any, len(params))
	for key, value := range params {
		copied[key] = value
	}
	return copied
}

func newJobID() string {
	var buffer [16]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buffer[:])
}

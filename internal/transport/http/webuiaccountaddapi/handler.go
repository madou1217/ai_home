// Package webuiaccountaddapi 提供「新增账号」OAuth 作业的 WebUI 管理入口。
//
// 六条路由与 Node 的 webui-account-routes.js 一一对应（浏览器看到的仍是
// /v0/webui/accounts/add*，这里只是 Node 回环调用的内部管理地址）：
//
//	POST /v1/management/webui/account-add
//	GET  /v1/management/webui/account-add/jobs/{jobId}
//	POST /v1/management/webui/account-add/jobs/{jobId}/callback
//	POST /v1/management/webui/account-add/jobs/{jobId}/cancel
//	POST /v1/management/webui/account-add/jobs/{jobId}/local-import
//	POST /v1/management/webui/account-add/jobs/{jobId}/install
//
// 作业引擎复用 application/accountauth（PurposeRegister：没有目标账号 = 注册新账号），
// 本包只做鉴权、DTO 与稳定错误码。PKCE、state、授权码与 Token 都留在应用层内存里，
// 传输层既不读取也不落库。
//
// 与宿主运行时的边界：
//   - loopback 回调捕获：redirect_uri 是 localhost:1455/54545 等 HTTP 回环地址时，
//     由 Go 的 oauthloopback 监听并直接收尾作业；端口被占用或自定义协议时降级为手填。
//   - 本机登录态导入：内置 <provider>-host-local 与插件 directImport 由 Go 直接完成；
//     localImporter 未装配时才显式返回 501。
//   - CLI 安装确认：Go 的 OAuth Flow 不依赖本地 CLI，install 对 Go 作业恒为
//     install_not_required（与不需要安装的作业给出的结论一致）。
package webuiaccountaddapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountauth"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/host/aihloginjob"
)

const (
	// Path 是新增账号作业的 WebUI 契约前缀。
	//
	// 刻意不挂在 /accounts/add 下：Go 的 ServeMux 会把
	// GET /accounts/add/jobs/{jobId} 与 GET /accounts/{provider}/{accountRef}/quota-reset-events
	// 判成互不包含的歧义模式（两者都能匹配 /accounts/add/jobs/quota-reset-events）。
	// 独立前缀与 account-activity 的处理一致，浏览器看到的仍是 /v0/webui/accounts/add*。
	Path = "/v1/management/webui/account-add"
	// JobsSuffix 由共享 wiring 拼在 Path 之后，构成单作业资源模式。
	JobsSuffix = "/jobs/{jobId}"
	// CallbackSuffix / CancelSuffix / CodeSuffix / LocalImportSuffix / InstallSuffix 是作业动作。
	CallbackSuffix    = JobsSuffix + "/callback"
	CancelSuffix      = JobsSuffix + "/cancel"
	CodeSuffix        = JobsSuffix + "/code"
	LocalImportSuffix = JobsSuffix + "/local-import"
	InstallSuffix     = JobsSuffix + "/install"

	// maxBodyBytes 与 Node 的 readRequestBody({maxBytes: 64 * 1024}) 一致。
	maxBodyBytes = 64 * 1024

	// deriveByGo 标注该响应由 Go 的作业引擎直接产出。
	deriveByGo = "go"

	// progress* 与 Node 的 AUTH_PROGRESS_STATES 逐字对齐。
	progressStarting            = "starting"
	progressAwaitingLoginMethod = "awaiting_login_method"
	progressAwaitingFolderTrust = "awaiting_folder_trust"
	progressAuthURLReady        = "auth_url_ready"
	progressAwaitingCode        = "awaiting_code"
	progressSubmittedCode       = "submitted_code"
	progressCompleted           = "completed"
	progressFailed              = "failed"
	progressCancelled           = "cancelled"
	progressExpired             = "expired"
)

// ErrInvalidDependencies 表示 Handler 缺少作业服务或鉴权策略。
var ErrInvalidDependencies = errors.New("新增账号作业接口依赖无效")

var (
	// ErrUnsupportedLocalSource 表示作业或 sourceId 不支持从本机导入。
	ErrUnsupportedLocalSource = errors.New("本机登录态来源不受支持")
	// ErrLocalSourceUnavailable 表示本机未发现可用登录态文件或凭据已失效。
	ErrLocalSourceUnavailable = errors.New("本机登录态来源不可用")
)

// Authorizer 校验管理密钥（与其它 /v1/management 接口同一权限域）。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Jobs 是新增账号作业需要的最小应用端口。
//
// 端口刻意使用本包的公开视图而不是应用层类型：应用层 Job 没有公开构造函数，
// 传输层测试无法伪造；同时响应字段的取舍只发生在一个适配器里。
type Jobs interface {
	Start(ctx context.Context, request StartRequest) (Started, error)
	GetJob(ctx context.Context, jobID string) (JobSnapshot, error)
	Complete(ctx context.Context, jobID, callback string) (JobSnapshot, error)
	Cancel(jobID string) (JobSnapshot, error)
}

// LoginJobs 是 CLI code-paste 登录作业端口（agy native-cli 等）。
type LoginJobs interface {
	Start(ctx context.Context, providerID string) (aihloginjob.Snapshot, error)
	Get(id string) (aihloginjob.Snapshot, bool)
	Cancel(id string) bool
	SubmitCode(id string, code string) bool
}

// JobLocalImporter 为等待中的 OAuth 作业执行本机登录态导入并收敛终态。
type JobLocalImporter interface {
	CompleteLocalImport(ctx context.Context, job JobSnapshot, sourceID string) (JobSnapshot, error)
}

// StartRequest 是一次注册型作业的起始命令。
type StartRequest struct {
	ProviderID            string
	AuthMode              string
	AuthStrategy          string
	LoginProvider         string
	AliasPoolParticipates *bool
}

// Started 是新建作业的公开结果：授权地址只在创建响应里交付一次。
type Started struct {
	Job              JobSnapshot
	AuthorizationURL string
	UserCode         string
}

// LoopbackCapture 是新增作业用的本机回调监听端口。
type LoopbackCapture = accountauth.LoopbackCapture

// LoopbackCaptureRequest / LoopbackCaptureResult 是端口使用的公开类型。
type (
	LoopbackCaptureRequest = accountauth.LoopbackCaptureRequest
	LoopbackCaptureResult  = accountauth.LoopbackCaptureResult
)

// Dependencies 汇总新增账号作业的依赖。
type Dependencies struct {
	Authorizer      Authorizer
	Jobs            Jobs
	LoginJobs       LoginJobs
	LocalImporter   JobLocalImporter
	LoopbackCapture LoopbackCapture
}

// Handler 是新增账号 OAuth 作业的 HTTP 入站适配器。
type Handler struct {
	authorizer      Authorizer
	jobs            Jobs
	loginJobs       LoginJobs
	localImporter   JobLocalImporter
	loopbackCapture LoopbackCapture
}

// NewHandler 创建默认失败关闭的 Handler。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Jobs == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer:      dependencies.Authorizer,
		jobs:            dependencies.Jobs,
		loginJobs:       dependencies.LoginJobs,
		localImporter:   dependencies.LocalImporter,
		loopbackCapture: dependencies.LoopbackCapture,
	}, nil
}

// startRequest 是新增作业的输入。
//
// 未支持的 authMode / authStrategy 由应用层显式返回稳定错误码（不会悄悄换流程）。
type startRequest struct {
	Provider              string `json:"provider"`
	AuthMode              string `json:"authMode"`
	AuthStrategy          string `json:"authStrategy"`
	LoginProvider         string `json:"loginProvider"`
	ReplaceExisting       bool   `json:"replaceExisting"`
	AliasPoolParticipates *bool  `json:"aliasPoolParticipates"`
	// Config 是浏览器原始配置；Kiro 等 Provider 把登录方式放在 config.loginProvider。
	Config *struct {
		LoginProvider string `json:"loginProvider"`
	} `json:"config"`
}

// callbackRequest 是浏览器回调的提交体，键与 Node 的同名输入一致。
type callbackRequest struct {
	CallbackURL string `json:"callbackUrl"`
}

// localImportRequest 是本机登录态导入的提交体。
type localImportRequest struct {
	SourceID string `json:"sourceId"`
}

// pendingResponse 是新增作业受理后的公开形状。
//
// 键名沿用历史 buildPendingOauthResponse（camelCase），前端无需改解析；
// callbackCapture* 由宿主回调监听填充，未启用时不出现在响应里。
type pendingResponse struct {
	OK                bool   `json:"ok"`
	Provider          string `json:"provider"`
	AccountRef        string `json:"accountRef"`
	Purpose           string `json:"purpose"`
	AuthMode          string `json:"authMode"`
	AuthStrategy      string `json:"authStrategy"`
	Status            string `json:"status"`
	JobID             string `json:"jobId"`
	AuthorizationURL  string `json:"authorizationUrl"`
	RedirectURI       string `json:"redirectUri"`
	UserCode          string `json:"userCode,omitempty"`
	QRImageDataURL    string `json:"qrImageDataUrl,omitempty"`
	ExpiresAt         int64  `json:"expiresAt"`
	PollIntervalMS    int    `json:"pollIntervalMs"`
	AuthProgressState string `json:"authProgressState"`
	SetupPhase        string `json:"setupPhase"`
	InstallRequired   bool   `json:"installRequired"`
	DerivedBy         string `json:"derivedBy"`
	// callbackCapture* 描述本机回调监听状态；未启用监听时按 omitempty 省略。
	CallbackCaptureStatus string `json:"callbackCaptureStatus,omitempty"`
	CallbackListeningURL  string `json:"callbackListeningUrl,omitempty"`
	CallbackCaptureError  string `json:"callbackCaptureError,omitempty"`
}

// jobResponse 是查询、回调与取消共享的成功 envelope。
type jobResponse struct {
	OK  bool        `json:"ok"`
	Job JobSnapshot `json:"job"`
}

// JobSnapshot 是作业的公开快照：状态使用 Node 的词汇，goStatus 保留 Go 原始状态。
//
// 不含授权码、state、PKCE 或 Token；AuthorizationURL / UserCode 只对仍在内存中的
// 活跃作业有值，用于从冲突响应恢复到同一个授权流程。终态作业和重启后的持久化
// 快照无法继续原流程，这两个字段为空。
type JobSnapshot struct {
	ID                string `json:"id"`
	Provider          string `json:"provider"`
	Purpose           string `json:"purpose"`
	Status            string `json:"status"`
	GoStatus          string `json:"goStatus"`
	AuthMode          string `json:"authMode"`
	AuthStrategy      string `json:"authStrategy,omitempty"`
	AuthProgressState string `json:"authProgressState"`
	AuthorizationURL  string `json:"authorizationUrl,omitempty"`
	VerificationURI   string `json:"verificationUri,omitempty"`
	RedirectURI       string `json:"redirectUri,omitempty"`
	UserCode          string `json:"userCode,omitempty"`
	QRImageDataURL    string `json:"qrImageDataUrl,omitempty"`
	AccountRef        string `json:"accountRef,omitempty"`
	CLIAccountID      int64  `json:"cliAccountId,omitempty"`
	FailureCode       string `json:"failureCode,omitempty"`
	Error             string `json:"error,omitempty"`
	Logs              string `json:"logs,omitempty"`
	Email             string `json:"email,omitempty"`
	DisplayName       string `json:"displayName,omitempty"`
	PlanType          string `json:"planType,omitempty"`
	CreatedAt         int64  `json:"createdAt"`
	UpdatedAt         int64  `json:"updatedAt"`
	FinishedAt        int64  `json:"finishedAt,omitempty"`
	ExpiresAt         int64  `json:"expiresAt,omitempty"`
}

// errorResponse 与 Node 的同名失败形状一致：error 是稳定错误族，code 是具体原因。
//
// JobID 只用于「同 Provider 已有进行中作业」：客户端据此打开现有进度继续授权，
// 而不是把 409 当成不可恢复的失败。
type errorResponse struct {
	OK      bool         `json:"ok"`
	Error   string       `json:"error"`
	Code    string       `json:"code,omitempty"`
	Message string       `json:"message,omitempty"`
	JobID   string       `json:"jobId,omitempty"`
	Job     *JobSnapshot `json:"job,omitempty"`
}

// ServeHTTP 先完成管理密钥鉴权，再按资源与动作分发。
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil || !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要有效的 Management Key", nil)
		return
	}
	path := strings.TrimSuffix(request.URL.Path, "/")
	if path == Path {
		handler.handleStart(response, request)
		return
	}
	if !strings.HasPrefix(path, Path+"/jobs/") {
		writeError(response, http.StatusNotFound, "not_found", "路由不存在", nil)
		return
	}
	handler.handleJob(response, request, strings.TrimPrefix(path, Path+"/jobs/"))
}

// handleStart 创建一个注册型 OAuth Job。
func (handler *Handler) handleStart(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 POST", nil)
		return
	}
	payload, err := decodeJSON[startRequest](request)
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_payload", "请求体必须是 JSON", nil)
		return
	}
	provider := strings.ToLower(strings.TrimSpace(payload.Provider))
	if provider == "" {
		writeError(response, http.StatusBadRequest, "invalid_payload", "provider 不能为空", nil)
		return
	}
	authMode := strings.TrimSpace(payload.AuthMode)
	if provider == "gemini" && strings.EqualFold(authMode, "oauth-browser") {
		writeError(response, http.StatusBadRequest, "gemini_google_oauth_disabled", "Google 登录已关闭：Gemini Code Assist 个人版已停用，请改用 Gemini API Key 或 Antigravity。", nil)
		return
	}
	strategy := strings.TrimSpace(payload.AuthStrategy)
	loginProvider := strings.TrimSpace(payload.LoginProvider)
	if loginProvider == "" && payload.Config != nil {
		loginProvider = strings.TrimSpace(payload.Config.LoginProvider)
	}
	// 浏览器「替换现有登录」：先取消同 Provider 的活动作业，再启动新的。
	if payload.ReplaceExisting {
		if finder, ok := handler.jobs.(interface{ ActiveJobForProvider(string) (string, bool) }); ok {
			if activeID, active := finder.ActiveJobForProvider(provider); active {
				_, _ = handler.jobs.Cancel(activeID)
			}
		}
	}

	if handler.shouldUseCLILogin(provider, authMode, strategy) {
		handler.startLoginJob(response, request, provider, authMode)
		return
	}

	started, err := handler.jobs.Start(request.Context(), StartRequest{
		ProviderID:            provider,
		AuthMode:              authMode,
		AuthStrategy:          strategy,
		LoginProvider:         loginProvider,
		AliasPoolParticipates: payload.AliasPoolParticipates,
	})
	if err != nil {
		if errors.Is(err, accountauth.ErrActiveJobExists) {
			handler.writeActiveJobConflict(response, request, provider)
			return
		}
		writeStartError(response, err)
		return
	}
	job := started.Job
	resolvedStrategy := strings.TrimSpace(job.AuthStrategy)
	if resolvedStrategy == "" {
		resolvedStrategy = strategy
	}
	job.AuthorizationURL = started.AuthorizationURL
	job.UserCode = started.UserCode
	job.RedirectURI = deriveRedirectURI(started.AuthorizationURL)
	var expiresAt time.Time
	if started.Job.ExpiresAt > 0 {
		expiresAt = time.UnixMilli(started.Job.ExpiresAt)
	}
	capture := handler.attachLoopbackCapture(
		request.Context(),
		job,
		expiresAt,
		accountauth.WebUIAccountsReturnURL(request.Header.Get("Origin"), request.Header.Get("Referer")),
	)
	writeJSON(response, http.StatusOK, pendingResponse{
		OK:                true,
		Provider:          job.Provider,
		AccountRef:        job.AccountRef,
		Purpose:           job.Purpose,
		AuthMode:          job.AuthMode,
		AuthStrategy:      resolvedStrategy,
		Status:            "pending",
		JobID:             job.ID,
		AuthorizationURL:  job.AuthorizationURL,
		RedirectURI:       job.RedirectURI,
		UserCode:          job.UserCode,
		ExpiresAt:         job.ExpiresAt,
		PollIntervalMS:    pollInterval(job.AuthMode),
		AuthProgressState: job.AuthProgressState,
		SetupPhase:        "",
		InstallRequired:   false,
		DerivedBy:         deriveByGo,

		CallbackCaptureStatus: capture.Status,
		CallbackListeningURL:  capture.ListeningURL,
		CallbackCaptureError:  capture.Error,
	})
}

// attachLoopbackCapture 为等待授权的浏览器 OAuth 作业启动本机回调监听。
//
// 只尝试一次：绑定失败（端口被占用等）不阻塞作业，前端仍可手动粘贴回调地址。
func (handler *Handler) attachLoopbackCapture(
	ctx context.Context,
	job JobSnapshot,
	expiresAt time.Time,
	returnURL string,
) LoopbackCaptureResult {
	if handler.loopbackCapture == nil ||
		strings.TrimSpace(job.RedirectURI) == "" ||
		strings.HasSuffix(strings.ToLower(strings.TrimSpace(job.AuthStrategy)), ":server-flow") {
		return LoopbackCaptureResult{}
	}
	jobID := job.ID
	return handler.loopbackCapture.Attach(ctx, LoopbackCaptureRequest{
		JobID:       jobID,
		RedirectURI: job.RedirectURI,
		ExpiresAt:   expiresAt,
		ProviderID:  job.Provider,
		Purpose:     job.Purpose,
		ReturnURL:   returnURL,
		IsActive: func(ctx context.Context) bool {
			snapshot, err := handler.jobs.GetJob(ctx, jobID)
			return err == nil && snapshot.Status == "running"
		},
		Complete: func(ctx context.Context, callbackURL string) error {
			_, err := handler.jobs.Complete(ctx, jobID, callbackURL)
			if errors.Is(err, accountauth.ErrJobNotPending) ||
				errors.Is(err, accountauth.ErrJobExpired) ||
				errors.Is(err, accountauth.ErrJobNotFound) {
				// 用户已经手动提交过回调，或作业已结束：回调已被别处消费。
				return nil
			}
			return err
		},
	})
}

// handleJob 分派单个作业的查询与动作。
func (handler *Handler) handleJob(response http.ResponseWriter, request *http.Request, rest string) {
	segments := strings.Split(strings.Trim(rest, "/"), "/")
	jobID := strings.TrimSpace(segments[0])
	if jobID == "" || len(segments) > 2 {
		writeError(response, http.StatusNotFound, "job_not_found", "OAuth Job 不存在", nil)
		return
	}
	action := ""
	if len(segments) == 2 {
		action = segments[1]
	}
	switch action {
	case "":
		handler.handleGet(response, request, jobID)
	case "callback":
		handler.handleCallback(response, request, jobID)
	case "cancel":
		handler.handleCancel(response, request, jobID)
	case "code":
		handler.handleLoginCode(response, request, jobID)
	case "local-import":
		handler.handleLocalImport(response, request, jobID)
	case "install":
		handler.handleInstall(response, request, jobID)
	default:
		writeError(response, http.StatusNotFound, "not_found", "路由不存在", nil)
	}
}

// startLoginJob 把 agy native-cli 启动委托给 Go CLI 登录作业引擎。
// shouldUseCLILogin 决定是否走原生 CLI 登录作业。
//
// agy 只有显式选择 native-cli 才走 CLI（默认是 Go 直连 Google OAuth）；
// qoder/grok/kimi/cline/CodeBuddy 家族的浏览器登录本来就是官方 CLI 流程，
// 由 aihloginjob 统一承载，不再要求 Node 本地作业。
// shouldUseCLILogin 判断该 Provider 的注册是否走 CLI 登录作业。
//
// 这里的名单是**产品允许列表**：只有已接入 loginJobs 的 Provider 才能走原生 CLI
// 登录。loginJobs 提供 Supports 时以它的探测为准；未提供时名单内按支持处理
// （保持旧行为）。codex 的 oauth-device 是设备码特例，单独判断。
//
// 它不是 manifest 能声明的事实——同一 Provider 在不同部署里可能没有 loginJobs——
// 所以不要改成合同字段或通用注册表。
func (handler *Handler) shouldUseCLILogin(provider, authMode, strategy string) bool {
	if handler.loginJobs == nil {
		return false
	}
	finder, _ := handler.loginJobs.(interface{ Supports(string) bool })
	var supports func(string) bool
	if finder != nil {
		supports = finder.Supports
	}
	return aihloginjob.UsesCLILoginJob(provider, authMode, strategy, supports)
}

func resolvedLoginAuthMode(authMode string) string {
	if mode := strings.TrimSpace(authMode); mode != "" {
		return mode
	}
	return "oauth-browser"
}

func (handler *Handler) startLoginJob(response http.ResponseWriter, request *http.Request, provider, authMode string) {
	snapshot, err := handler.loginJobs.Start(request.Context(), provider)
	if err != nil {
		writeError(response, http.StatusBadGateway, "login_job_start_failed", "CLI 登录作业启动失败", nil)
		return
	}
	progress := strings.TrimSpace(snapshot.Progress)
	if progress == "" {
		if strings.TrimSpace(snapshot.AuthURL) != "" {
			progress = progressAuthURLReady
		} else {
			progress = progressStarting
		}
	}
	writeJSON(response, http.StatusOK, pendingResponse{
		OK:                true,
		Provider:          provider,
		Purpose:           string(accountauth.PurposeRegister),
		AuthMode:          resolvedLoginAuthMode(authMode),
		AuthStrategy:      "native-cli",
		Status:            "pending",
		JobID:             snapshot.ID,
		AuthorizationURL:  snapshot.AuthURL,
		UserCode:          snapshot.UserCode,
		QRImageDataURL:    snapshot.QRImageDataURL,
		ExpiresAt:         Millis(snapshot.ExpiresAt),
		PollIntervalMS:    1000,
		AuthProgressState: progress,
		DerivedBy:         deriveByGo,
	})
}

// handleLoginCode 把用户粘贴的授权码写回 CLI 登录作业。
func (handler *Handler) handleLoginCode(response http.ResponseWriter, request *http.Request, jobID string) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 POST", nil)
		return
	}
	if handler.loginJobs == nil {
		writeError(response, http.StatusNotFound, "job_not_found", "CLI 登录作业不存在", nil)
		return
	}
	payload, err := decodeJSON[struct {
		Code string `json:"code"`
	}](request)
	if err != nil || strings.TrimSpace(payload.Code) == "" {
		writeError(response, http.StatusBadRequest, "invalid_payload", "code 不能为空", nil)
		return
	}
	if !handler.loginJobs.SubmitCode(jobID, strings.TrimSpace(payload.Code)) {
		writeError(response, http.StatusConflict, "job_not_running", "CLI 登录作业不在运行", nil)
		return
	}
	snapshot, ok := handler.loginJobs.Get(jobID)
	if !ok {
		writeError(response, http.StatusNotFound, "job_not_found", "CLI 登录作业不存在", nil)
		return
	}
	writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: loginJobSnapshot(snapshot)})
}

// loginJobSnapshot 把 CLI 作业快照投影成 account-add 的公开作业形状。
func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

func loginJobSnapshot(snapshot aihloginjob.Snapshot) JobSnapshot {
	status := "running"
	progress := strings.TrimSpace(snapshot.Progress)
	if progress == "" {
		progress = progressStarting
	}
	if snapshot.Status == aihloginjob.StatusRunning && progress != progressSubmittedCode {
		lowerLogs := strings.ToLower(snapshot.Logs)
		switch {
		case containsAny(lowerLogs, "submitted", "写回", "已回填"):
			progress = progressSubmittedCode
		case containsAny(lowerLogs, "authorization code", "授权码"):
			progress = progressAwaitingCode
		case progress == progressStarting && containsAny(lowerLogs, "trust parent folder", "folder trust"):
			progress = progressAwaitingFolderTrust
		case progress == progressStarting && containsAny(lowerLogs, "select login method"):
			progress = progressAwaitingLoginMethod
		case progress == progressStarting && strings.TrimSpace(snapshot.AuthURL) != "":
			progress = progressAuthURLReady
		}
	}
	switch snapshot.Status {
	case aihloginjob.StatusSucceeded:
		status, progress = "succeeded", progressCompleted
	case aihloginjob.StatusFailed:
		lowerError := strings.ToLower(strings.TrimSpace(snapshot.Error))
		if containsAny(lowerError, "expired", "timed out", "timeout", "超时") {
			status, progress = "expired", progressExpired
		} else {
			status, progress = "failed", progressFailed
		}
	case aihloginjob.StatusCancelled:
		status, progress = "cancelled", progressCancelled
	case aihloginjob.StatusExpired:
		status, progress = "expired", progressExpired
	}
	purpose := string(accountauth.PurposeRegister)
	if snapshot.Reauth {
		purpose = string(accountauth.PurposeReauth)
	}
	authMode := "oauth-browser"
	if strings.EqualFold(strings.TrimSpace(snapshot.Provider), "codex") {
		authMode = "oauth-device"
	}
	failureCode := snapshot.FailureCode
	if failureCode == "" {
		failureCode = snapshot.Error
	}
	return JobSnapshot{
		ID:                snapshot.ID,
		Provider:          snapshot.Provider,
		Purpose:           purpose,
		Status:            status,
		GoStatus:          string(snapshot.Status),
		AuthMode:          authMode,
		AuthStrategy:      "native-cli",
		AuthProgressState: progress,
		AuthorizationURL:  snapshot.AuthURL,
		VerificationURI:   snapshot.AuthURL,
		UserCode:          snapshot.UserCode,
		QRImageDataURL:    snapshot.QRImageDataURL,
		AccountRef:        snapshot.AccountRef,
		CLIAccountID:      snapshot.CLIAccountID,
		FailureCode:       failureCode,
		Error:             snapshot.Error,
		Logs:              snapshot.Logs,
		CreatedAt:         Millis(snapshot.StartedAt),
		UpdatedAt:         Millis(snapshot.UpdatedAt),
		ExpiresAt:         Millis(snapshot.ExpiresAt),
	}
}

// handleGet 返回作业快照；内存终态被清理时由适配器回落持久化记录。
func (handler *Handler) handleGet(response http.ResponseWriter, request *http.Request, jobID string) {
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET", nil)
		return
	}
	job, err := handler.jobs.GetJob(request.Context(), jobID)
	if err != nil {
		if errors.Is(err, accountauth.ErrJobNotFound) && handler.loginJobs != nil {
			if snapshot, ok := handler.loginJobs.Get(jobID); ok {
				writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: loginJobSnapshot(snapshot)})
				return
			}
		}
		writeLookupError(response, err, nil)
		return
	}
	writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: job})
}

// handleCallback 把浏览器回调交给应用层完成换码与账号写入。
func (handler *Handler) handleCallback(response http.ResponseWriter, request *http.Request, jobID string) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 POST", nil)
		return
	}
	payload, err := decodeJSON[callbackRequest](request)
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_callback_url", "请求体必须是 JSON", nil)
		return
	}
	callbackURL := strings.TrimSpace(payload.CallbackURL)
	if callbackURL == "" {
		writeError(response, http.StatusBadRequest, "invalid_callback_url", "callbackUrl 不能为空", nil)
		return
	}
	job, err := handler.jobs.Complete(request.Context(), jobID, callbackURL)
	if err != nil {
		if errors.Is(err, accountauth.ErrJobNotFound) && handler.loginJobs != nil {
			if _, exists := handler.loginJobs.Get(jobID); exists {
				if !handler.loginJobs.SubmitCode(jobID, callbackURL) {
					writeError(response, http.StatusConflict, "job_not_running", "CLI 登录作业不在运行", nil)
					return
				}
				if snapshot, ok := handler.loginJobs.Get(jobID); ok {
					writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: loginJobSnapshot(snapshot)})
					return
				}
			}
		}
		var view *JobSnapshot
		if current, lookupErr := handler.jobs.GetJob(request.Context(), jobID); lookupErr == nil {
			view = &current
		}
		writeCallbackError(response, err, view)
		return
	}
	writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: job})
}

// handleCancel 取消等待中的作业；已消失的作业按 Node 的语义收尾为 cancelled。
func (handler *Handler) handleCancel(response http.ResponseWriter, request *http.Request, jobID string) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 POST", nil)
		return
	}
	if handler.loginJobs != nil {
		if snapshot, ok := handler.loginJobs.Get(jobID); ok {
			handler.loginJobs.Cancel(jobID)
			snapshot.Status = aihloginjob.StatusCancelled
			writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: loginJobSnapshot(snapshot)})
			return
		}
	}
	job, err := handler.jobs.Cancel(jobID)
	if err == nil {
		writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: job})
		return
	}
	if errors.Is(err, accountauth.ErrJobNotFound) {
		// 与 Node 的本地 cancelJob 对齐：作业已结束或已被清理也返回成功，
		// 前端可以据此关闭进度弹窗，而不是卡在 running。
		writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: JobSnapshot{
			ID: jobID, Status: "cancelled", GoStatus: string(accountauth.StatusCancelled),
			AuthProgressState: progressCancelled,
			FailureCode:       "job_not_found",
		}})
		return
	}
	// Node 的 cancelJob 对「已不在运行」的作业直接返回 ok + 快照；这里保持同一结论。
	if errors.Is(err, accountauth.ErrJobNotPending) || errors.Is(err, accountauth.ErrJobExpired) {
		writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: job})
		return
	}
	writeCallbackError(response, err, nil)
}

// handleLocalImport 从宿主本机登录态导入并去重注册账号；未装配导入端口时返回 501。
func (handler *Handler) handleLocalImport(response http.ResponseWriter, request *http.Request, jobID string) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 POST", nil)
		return
	}
	payload, err := decodeJSON[localImportRequest](request)
	if err != nil || strings.TrimSpace(payload.SourceID) == "" {
		writeError(response, http.StatusBadRequest, "missing_source_id", "sourceId 不能为空", nil)
		return
	}
	sourceID := strings.TrimSpace(payload.SourceID)
	job, lookupErr := handler.jobs.GetJob(request.Context(), jobID)
	if lookupErr != nil {
		writeLookupError(response, lookupErr, nil)
		return
	}
	if handler.localImporter == nil {
		writeError(
			response,
			http.StatusNotImplemented,
			"local_import_unsupported",
			"未装配本机登录态导入端口，暂不支持对 Go 作业执行本机导入。",
			&job,
		)
		return
	}
	if job.Status != "running" {
		writeError(response, http.StatusConflict, "job_not_pending", "OAuth Job 已被处理或结束", &job)
		return
	}
	completed, importErr := handler.localImporter.CompleteLocalImport(request.Context(), job, sourceID)
	if importErr != nil {
		latest := &job
		if current, getErr := handler.jobs.GetJob(request.Context(), jobID); getErr == nil {
			latest = &current
		}
		switch {
		case errors.Is(importErr, ErrUnsupportedLocalSource):
			writeError(response, http.StatusBadRequest, "unsupported_auth_source", "该本机登录态来源不受支持", latest)
		case errors.Is(importErr, ErrLocalSourceUnavailable):
			writeJSON(response, http.StatusConflict, errorResponse{
				OK:      false,
				Error:   "auth_source_unavailable",
				Code:    "auth_source_unavailable:" + sourceID,
				Message: "未检测到可用的本机登录态，请确认客户端已登录。",
				Job:     latest,
			})
		default:
			writeCallbackError(response, importErr, latest)
		}
		return
	}
	writeJSON(response, http.StatusOK, jobResponse{OK: true, Job: completed})
}

// handleInstall 明确 Go 作业不需要 CLI 安装确认。
func (handler *Handler) handleInstall(response http.ResponseWriter, request *http.Request, jobID string) {
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 POST", nil)
		return
	}
	job, lookupErr := handler.jobs.GetJob(request.Context(), jobID)
	if lookupErr != nil {
		writeLookupError(response, lookupErr, nil)
		return
	}
	writeError(response, http.StatusBadRequest, "install_not_required", "该登录任务不需要安装本地 CLI。", &job)
}

// NewJobView 把应用层快照翻译成 Node 词汇的公开视图。
func NewJobView(job accountauth.Job) JobSnapshot {
	account := job.Account()
	status := job.Status()
	failureCode := job.FailureCode()
	errorMessage := ""
	switch status {
	case accountauth.StatusFailed:
		errorMessage = accountauth.FailureMessage(failureCode)
		if errorMessage == "" {
			errorMessage = "授权失败，请查看服务端日志。"
		}
	case accountauth.StatusExpired, accountauth.StatusCancelled:
		errorMessage = accountauth.FailureLogLine(status, failureCode)
	}
	logs := accountauth.FailureLogLine(status, failureCode)
	if logs == "" {
		switch strings.ToLower(strings.TrimSpace(job.AuthMode())) {
		case "oauth-device":
			logs = "等待设备授权确认…"
		case "oauth-browser":
			logs = "等待浏览器回调，或粘贴回调地址…"
		default:
			logs = "等待授权…"
		}
	}
	rawAuthURL := strings.TrimSpace(job.AuthorizationURL())
	verificationURI := ""
	if strings.EqualFold(strings.TrimSpace(job.AuthMode()), "oauth-device") {
		verificationURI = rawAuthURL
	}
	updatedAt := Millis(job.FinishedAt())
	if updatedAt == 0 {
		updatedAt = Millis(job.CreatedAt())
	}
	return JobSnapshot{
		ID:                job.ID(),
		Provider:          job.ProviderID(),
		Purpose:           string(job.Purpose()),
		Status:            NodeStatus(status),
		GoStatus:          string(status),
		AuthMode:          job.AuthMode(),
		AuthStrategy:      job.AuthStrategy(),
		AuthProgressState: progressState(status, job.AuthMode()),
		AuthorizationURL:  rawAuthURL,
		VerificationURI:   verificationURI,
		UserCode:          job.UserCode(),
		AccountRef:        job.AccountRef().String(),
		CLIAccountID:      job.CLIAccountID().Int64(),
		FailureCode:       failureCode,
		Error:             errorMessage,
		Logs:              logs,
		Email:             account.Email,
		DisplayName:       account.DisplayName,
		PlanType:          account.PlanType,
		CreatedAt:         Millis(job.CreatedAt()),
		UpdatedAt:         updatedAt,
		FinishedAt:        Millis(job.FinishedAt()),
		ExpiresAt:         Millis(job.ExpiresAt()),
	}
}

// NodeStatus 把 Go 的作业状态翻译成 Node 公开状态。
func NodeStatus(status accountauth.Status) string {
	switch status {
	case accountauth.StatusPending, accountauth.StatusProcessing:
		return "running"
	case accountauth.StatusCompleted:
		return "succeeded"
	case accountauth.StatusFailed:
		return "failed"
	case accountauth.StatusCancelled:
		return "cancelled"
	case accountauth.StatusExpired:
		return "expired"
	default:
		return "running"
	}
}

// progressState 与 Node 的 resolveProgressState 逐项对齐。
func progressState(status accountauth.Status, authMode string) string {
	switch status {
	case accountauth.StatusProcessing:
		return progressSubmittedCode
	case accountauth.StatusCompleted:
		return progressCompleted
	case accountauth.StatusFailed:
		return progressFailed
	case accountauth.StatusCancelled:
		return progressCancelled
	case accountauth.StatusExpired:
		return progressExpired
	case accountauth.StatusPending:
		if authMode == "oauth-device" || authMode == "oauth-refresh-token" {
			return progressAwaitingCode
		}
		return progressAuthURLReady
	default:
		return progressAuthURLReady
	}
}

// pollInterval 与 Node 的展示间隔一致：浏览器回调用 1s，设备码用 2s。
func pollInterval(authMode string) int {
	if authMode == "oauth-device" {
		return 2000
	}
	return 1000
}

// deriveRedirectURI 从授权地址里取回调地址；oauthloopback 用同一个参数启动监听。
func deriveRedirectURI(authorizationURL string) string {
	return accountauth.RedirectURIFromAuthorizationURL(authorizationURL)
}

// Millis 输出 Node 侧使用的毫秒时间戳；零值输出 0。
func Millis(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UTC().UnixMilli()
}

// decodeJSON 读取受限请求体并解析为 T。
func decodeJSON[T any](request *http.Request) (T, error) {
	var value T
	body, err := io.ReadAll(io.LimitReader(request.Body, maxBodyBytes))
	if err != nil {
		return value, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return value, nil
	}
	if err := json.Unmarshal(body, &value); err != nil {
		return value, err
	}
	return value, nil
}

// writeStartError 映射创建作业的失败。
// writeActiveJobConflict 把已有作业的 ID 一并返回，前端可打开现有进度或重试替换。
func (handler *Handler) writeActiveJobConflict(response http.ResponseWriter, request *http.Request, provider string) {
	if finder, ok := handler.jobs.(interface{ ActiveJobForProvider(string) (string, bool) }); ok {
		if activeID, active := finder.ActiveJobForProvider(provider); active {
			var job *JobSnapshot
			if snapshot, getErr := handler.jobs.GetJob(request.Context(), activeID); getErr == nil {
				job = &snapshot
			}
			writeJSON(response, http.StatusConflict, errorResponse{
				OK:      false,
				Error:   "oauth_job_already_running",
				Code:    "oauth_job_already_running",
				Message: "该 Provider 已有进行中的登录任务",
				JobID:   activeID,
				Job:     job,
			})
			return
		}
	}
	writeError(response, http.StatusConflict, "oauth_job_already_running", "该 Provider 已有进行中的登录任务", nil)
}

func writeStartError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accountauth.ErrUnsupportedProvider):
		writeError(response, http.StatusBadRequest, "unsupported_provider", "Go 尚未承接该 Provider 的 OAuth 登录", nil)
	case errors.Is(err, accountauth.ErrActiveJobExists):
		writeError(response, http.StatusConflict, "oauth_job_already_running", "该 Provider 已有进行中的登录任务", nil)
	case errors.Is(err, accountauth.ErrJobCapacity):
		writeError(response, http.StatusServiceUnavailable, "job_capacity_exhausted", "登录任务服务暂时繁忙", nil)
	case errors.Is(err, accountauth.ErrUnsupportedAuthMode):
		writeError(response, http.StatusBadRequest, "unsupported_auth_mode", "认证方式不受支持", nil)
	case errors.Is(err, accountauth.ErrUnsupportedAuthStrategy):
		writeError(response, http.StatusBadRequest, "unsupported_auth_strategy", "不支持的 OAuth 登录策略", nil)
	case errors.Is(err, accountauth.ErrUnsupportedLoginProvider):
		writeError(response, http.StatusBadRequest, "unsupported_login_provider", "不支持的上游登录提供方", nil)
	case errors.Is(err, accountauth.ErrInvalidStartRequest):
		writeError(response, http.StatusBadRequest, "invalid_request", "登录任务请求无效", nil)
	case errors.Is(err, accountauth.ErrProviderUnavailable):
		writeError(response, http.StatusBadGateway, "provider_unavailable", "OAuth Provider 暂时不可用", nil)
	case errors.Is(err, accountauth.ErrProviderRejected):
		writeError(response, http.StatusBadGateway, "provider_rejected", "OAuth Provider 拒绝授权", nil)
	default:
		writeError(response, http.StatusInternalServerError, "internal_error", "登录任务服务内部错误", nil)
	}
}

// writeCallbackError 映射完成回调的失败。
func writeCallbackError(response http.ResponseWriter, err error, job *JobSnapshot) {
	switch {
	case errors.Is(err, accountauth.ErrJobNotFound):
		writeError(response, http.StatusNotFound, "job_not_found", "OAuth Job 不存在", job)
	case errors.Is(err, accountauth.ErrJobExpired):
		writeError(response, http.StatusGone, "job_expired", "OAuth Job 已过期", job)
	case errors.Is(err, accountauth.ErrJobNotPending):
		writeError(response, http.StatusConflict, "job_not_pending", "OAuth Job 已被处理或结束", job)
	case errors.Is(err, accountauth.ErrInvalidCallback):
		writeError(response, http.StatusBadRequest, "invalid_callback", "OAuth 回调格式无效：请粘贴授权完成后浏览器地址栏里的完整回调地址（或对应的授权码/参数）。", job)
	case errors.Is(err, accountauth.ErrStateMismatch):
		writeError(response, http.StatusBadRequest, "state_mismatch", "OAuth 回调与当前 Job 不匹配", job)
	case errors.Is(err, accountauth.ErrProviderRejected):
		writeError(response, http.StatusBadGateway, "provider_rejected", "OAuth Provider 拒绝授权", job)
	case errors.Is(err, accountauth.ErrProviderUnavailable):
		writeError(response, http.StatusBadGateway, "provider_unavailable", "OAuth Provider 暂时不可用", job)
	case errors.Is(err, accountauth.ErrInvalidArtifacts):
		writeError(response, http.StatusInternalServerError, "invalid_artifacts", "OAuth 官方 artifact 无效", job)
	case errors.Is(err, accountapp.ErrAccountConflict):
		writeError(response, http.StatusConflict, "account_conflict", "该 Provider 账号已经存在", job)
	case errors.Is(err, accountapp.ErrCLIAccountIDExhausted):
		writeError(response, http.StatusConflict, "cli_account_id_exhausted", "Provider 数字别名已经耗尽", job)
	default:
		writeError(response, http.StatusInternalServerError, "internal_error", "登录任务服务内部错误", job)
	}
}

// writeLookupError 映射查询失败。
func writeLookupError(response http.ResponseWriter, err error, job *JobSnapshot) {
	if errors.Is(err, accountauth.ErrJobNotFound) {
		writeError(response, http.StatusNotFound, "job_not_found", "OAuth Job 不存在", job)
		return
	}
	writeError(response, http.StatusInternalServerError, "internal_error", "登录任务服务内部错误", job)
}

// writeError 输出与 Node 同形的失败 envelope。
func writeError(response http.ResponseWriter, status int, code, message string, job *JobSnapshot) {
	writeJSON(response, status, errorResponse{
		OK: false, Error: code, Code: code, Message: message, Job: job,
	})
}

// writeJSON 输出 no-store JSON 响应。
func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

// Package aihloginjob 是 CodeBuddy / WorkBuddy 家族登录作业的 Go 引擎。
//
// 职责：在后台用临时投影跑官方 CLI 登录（复用 internal/host/aihlogin），把日志、
// 授权链接、状态与最终账号收敛成可轮询的快照。站点选择菜单按 provider 自动回答。
// HTTP 路由不在本包：路由层只做鉴权与快照序列化。
package aihloginjob

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/host/aihlogin"
	"github.com/madou1217/ai_home/internal/host/clilogin"
)

// Status 是作业生命周期状态。
type Status string

const (
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusExpired   Status = "expired"
)

const (
	logLimitBytes = 64 * 1024
	// DefaultJobTTL 与 Node 登录作业的等待窗口一致。
	DefaultJobTTL = 10 * time.Minute
)

// ErrInvalidRequest 表示作业参数无效。
var ErrInvalidRequest = errors.New("invalid login job request")

var (
	loginURLPattern = regexp.MustCompile("https://(?:www\\.)?(?:codebuddy|workbuddy)\\.(?:ai|cn)/login\\?[^\\s\"'\x60\x1b]+")
	// genericAuthURLPattern 捕获 codex/grok/qoder/kimi/cline 等官方 CLI 输出的授权链接。
	genericAuthURLPattern = regexp.MustCompile("https://[^\\s\"'\x60\x1b]+")
	deviceCodePattern     = regexp.MustCompile(`\b([A-Z0-9]{4,5}-[A-Z0-9]{4,5})\b`)
	awaitingCodePattern   = regexp.MustCompile(`(?i)(authorization\s+code|enter\s+.*code|粘贴.*授权码|输入.*授权码)`)
	siteMenuPattern       = regexp.MustCompile("(?i)Select login method")
	siteMenuAdvance       = regexp.MustCompile("(?i)Waiting for auth|Successfully|Logged in|登录成功")
	qrImagePattern        = regexp.MustCompile(`(?m)^QR_IMAGE=([^\r\n]+)\r?$`)
	ansiEscapePattern     = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")
)

const maxQRImageBytes = 512 * 1024

// Snapshot 是给轮询方的最小作业视图。
type Snapshot struct {
	ID           string
	Provider     string
	Status       Status
	Logs           string
	AuthURL        string
	UserCode       string
	QRImageDataURL string
	AccountRef     string
	CLIAccountID int64
	// Reauth 表示这是已有账号的原地重新认证作业。
	Reauth bool
	// FailureCode 是已知失败类型的稳定公开码；未知失败为空，由 Error 兜底。
	FailureCode string
	// Progress 是 CLI 交互进度（starting / auth_url_ready / await_code /
	// login_method_selected / folder_trust_selected / submitted_code 等）。
	Progress  string
	Error     string
	StartedAt time.Time
	UpdatedAt time.Time
	ExpiresAt time.Time
}

// RunFunc 与 aihlogin.Run 同签名，便于测试注入。
type RunFunc func(context.Context, aihlogin.Options) (accountcore.Account, error)

// PromptRule 是静态提示自动回答：日志命中 Pattern 且规则未触发过时写 Response。
type PromptRule struct {
	ID       string
	Pattern  *regexp.Regexp
	Response string
	// Progress 非空时在该提示被回答后更新作业进度。
	Progress string
}

// defaultPromptRules 返回 Provider 的默认提示规则（与 Node 登录策略同语义）。
func defaultPromptRules(provider string) []PromptRule {
	switch provider {
	case "gemini":
		// Node: 文件夹信任自动选择 2. Trust parent folder。
		return []PromptRule{{
			ID:       "gemini-folder-trust",
			Pattern:  regexp.MustCompile("(?is)Do you trust the files in this folder.*Trust parent folder"),
			Response: "2\r",
			Progress: "folder_trust_selected",
		}}
	case "agy":
		// Node: 登录方式菜单自动选择 1. Google OAuth。三个条目必须同时出现，
		// 否则「恢复上次会话」这类同形菜单会被误答。
		return []PromptRule{{
			ID:       "agy-login-method",
			Pattern:  regexp.MustCompile("(?is)Select login method.*Google OAuth.*Google Cloud project"),
			Response: "1\r",
			Progress: "login_method_selected",
		}}
	default:
		return nil
	}
}

// Options 是 Manager 的依赖。
type Options struct {
	AIHomeDir   string
	HostHomeDir string
	Run         RunFunc
	Clock       func() time.Time
	// SiteMenuDownDelay 是站点菜单下移与回车之间的等待；默认 900ms（真机标定）。
	SiteMenuDownDelay time.Duration
	// JobTTL 是等待用户完成 CLI 登录的最长时间；<=0 时用 DefaultJobTTL。
	JobTTL time.Duration
	// PromptRules 覆盖默认提示规则（测试注入）。
	PromptRules []PromptRule
	// OnAccountPersisted 在 CLI 登录成功写入/替换账号后回调；供清理旧
	// auth_invalid/阻塞并刷新运行态。回调失败不能改写登录结果。
	OnAccountPersisted func(ctx context.Context, account accountcore.Account)
}

type job struct {
	id        string
	provider  string
	targetRef accountcore.AccountRef
	status    Status
	logs           strings.Builder
	authURL        string
	userCode       string
	qrImageDataURL string
	progress       string
	account   accountcore.Account
	err       error
	started   time.Time
	updated   time.Time
	expiresAt time.Time
	cancel    context.CancelFunc
	answered  bool
	expire    *time.Timer
	input     *io.PipeWriter
	rules     []PromptRule
	fired     map[string]bool
	mu        *sync.Mutex
}

// Manager 管理内存中的登录作业（进程重启即失效，与 Node 的内存作业一致）。
type Manager struct {
	options Options
	mu      sync.Mutex
	jobs    map[string]*job
}

// NewManager 创建作业管理器。
func NewManager(options Options) *Manager {
	if options.Run == nil {
		options.Run = runDefault
	}
	if options.Clock == nil {
		options.Clock = time.Now
	}
	if options.SiteMenuDownDelay <= 0 {
		options.SiteMenuDownDelay = 900 * time.Millisecond
	}
	if options.JobTTL <= 0 {
		options.JobTTL = DefaultJobTTL
	}
	return &Manager{options: options, jobs: make(map[string]*job)}
}

// runDefault 按 Provider 分派登录 Runner：CodeBuddy 家族走临时投影登录，
// 已迁移的原生 CLI（agy）走通用 CLI 登录。未迁移的 Provider 由 clilogin
// 明确报错，不回退 Node。
func runDefault(ctx context.Context, options aihlogin.Options) (accountcore.Account, error) {
	if codebuddyfamilystorage.IsFamilyProvider(options.ProviderID) {
		return aihlogin.Run(ctx, options)
	}
	return clilogin.Run(ctx, clilogin.Options{
		AIHomeDir:        options.AIHomeDir,
		HostHomeDir:      options.HostHomeDir,
		ProviderID:       options.ProviderID,
		Stdin:            options.Stdin,
		Stdout:           options.Stdout,
		Stderr:           options.Stderr,
		TargetAccountRef: options.TargetAccountRef,
	})
}

// Supports 报告该 Provider 是否有 Go CLI 登录实现（CodeBuddy 家族或 clilogin 已登记）。
func (manager *Manager) Supports(providerID string) bool {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	if provider == "" {
		return false
	}
	if codebuddyfamilystorage.IsFamilyProvider(provider) {
		return true
	}
	return clilogin.Supported(provider)
}

// SupportsReauth 报告登录作业引擎能否原地替换已有账号凭据。
//
// 通用 CLI 登录（clilogin）与 CodeBuddy 家族登录（aihlogin.Run）都消费
// TargetAccountRef，统一经 credentialregister.Reauthenticate 做同身份原地替换；
// 因此原地重登支持面与 Supports 同源，不再单独维护一份排除名单。
func (manager *Manager) SupportsReauth(providerID string) bool {
	return manager.Supports(providerID)
}

// Start 启动一次注册型登录作业并立即返回快照。
func (manager *Manager) Start(ctx context.Context, providerID string) (Snapshot, error) {
	return manager.start(ctx, providerID, accountcore.AccountRef(""))
}

// StartReauth 启动一次已有账号的原地重新认证作业。
//
// 登录成功后凭据必须派生到 targetAccountRef，替换目标账号凭据与资料，
// 不会新建另一个账号；身份不一致时作业失败。
func (manager *Manager) StartReauth(
	ctx context.Context,
	providerID string,
	targetAccountRef accountcore.AccountRef,
) (Snapshot, error) {
	if !targetAccountRef.IsValid() ||
		strings.TrimSpace(providerID) == "" ||
		!manager.SupportsReauth(providerID) {
		return Snapshot{}, ErrInvalidRequest
	}
	return manager.start(ctx, providerID, targetAccountRef)
}

func (manager *Manager) start(
	ctx context.Context,
	providerID string,
	targetAccountRef accountcore.AccountRef,
) (Snapshot, error) {
	if manager == nil || strings.TrimSpace(providerID) == "" {
		return Snapshot{}, ErrInvalidRequest
	}
	id, err := newJobID()
	if err != nil {
		return Snapshot{}, err
	}
	// HTTP 请求返回后 request ctx 会取消；作业必须脱离请求生命周期，只能用
	// Manager.Cancel 显式终止，否则数据库/PTY 会在启动阶段被取消。
	jobCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	now := manager.options.Clock()
	entry := &job{
		id:        id,
		provider:  strings.ToLower(strings.TrimSpace(providerID)),
		targetRef: targetAccountRef,
		status:    StatusRunning,
		progress:  "starting",
		started:   now,
		updated:   now,
		expiresAt: now.Add(manager.options.JobTTL),
		cancel:    cancel,
		mu:        &manager.mu,
	}
	entry.rules = manager.options.PromptRules
	if len(entry.rules) == 0 {
		entry.rules = defaultPromptRules(entry.provider)
	}
	entry.fired = make(map[string]bool)
	manager.mu.Lock()
	manager.jobs[id] = entry
	manager.mu.Unlock()
	entry.expire = time.AfterFunc(manager.options.JobTTL, func() { manager.expire(id) })
	reader, writer := io.Pipe()
	entry.input = writer
	go manager.run(jobCtx, entry, reader, writer)
	return manager.snapshot(entry), nil
}

// Get 返回作业快照。
func (manager *Manager) Get(id string) (Snapshot, bool) {
	if manager == nil {
		return Snapshot{}, false
	}
	manager.mu.Lock()
	entry, ok := manager.jobs[id]
	manager.mu.Unlock()
	if !ok {
		return Snapshot{}, false
	}
	return manager.snapshot(entry), true
}

// SubmitCode 把用户粘贴的授权码写回 CLI（agy 等 code-paste 登录）。
// 返回 false 表示作业不存在或已不在运行。
func (manager *Manager) SubmitCode(id string, code string) bool {
	if manager == nil {
		return false
	}
	text := strings.TrimSpace(code)
	if text == "" {
		return false
	}
	manager.mu.Lock()
	entry, ok := manager.jobs[id]
	manager.mu.Unlock()
	if !ok {
		return false
	}
	entry.mu.Lock()
	running := entry.status == StatusRunning
	input := entry.input
	entry.updated = manager.options.Clock()
	if running {
		entry.progress = "submitted_code"
	}
	entry.mu.Unlock()
	if !running || input == nil {
		return false
	}
	_, err := input.Write([]byte(text + "\r"))
	return err == nil
}

// Cancel 取消运行中的作业。
func (manager *Manager) Cancel(id string) bool {
	if manager == nil {
		return false
	}
	manager.mu.Lock()
	entry, ok := manager.jobs[id]
	manager.mu.Unlock()
	if !ok {
		return false
	}
	entry.mu.Lock()
	if entry.status == StatusRunning {
		entry.status = StatusCancelled
		entry.progress = "cancelled"
		entry.updated = manager.options.Clock()
	}
	if entry.expire != nil {
		entry.expire.Stop()
	}
	cancel := entry.cancel
	entry.mu.Unlock()
	cancel()
	return true
}

// expire 把仍等待授权的作业标记为过期并取消 CLI 进程。
func (manager *Manager) expire(id string) {
	manager.mu.Lock()
	entry, ok := manager.jobs[id]
	manager.mu.Unlock()
	if !ok {
		return
	}
	entry.mu.Lock()
	if entry.status != StatusRunning {
		entry.mu.Unlock()
		return
	}
	entry.status = StatusExpired
	entry.progress = "expired"
	entry.updated = manager.options.Clock()
	cancel := entry.cancel
	entry.mu.Unlock()
	cancel()
}

func (manager *Manager) run(ctx context.Context, entry *job, stdinReader *io.PipeReader, stdinWriter *io.PipeWriter) {
	defer stdinWriter.Close()
	writer := &logWriter{manager: manager, entry: entry, input: stdinWriter}
	account, err := manager.options.Run(ctx, aihlogin.Options{
		AIHomeDir:        manager.options.AIHomeDir,
		HostHomeDir:      manager.options.HostHomeDir,
		ProviderID:       entry.provider,
		Stdin:            stdinReader,
		Stdout:           writer,
		Stderr:           writer,
		TargetAccountRef: entry.targetRef,
	})
	if err == nil && manager.options.OnAccountPersisted != nil {
		hookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		manager.options.OnAccountPersisted(hookCtx, account)
		cancel()
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	entry.updated = manager.options.Clock()
	if entry.expire != nil {
		entry.expire.Stop()
	}
	switch {
	case entry.status == StatusCancelled || entry.status == StatusExpired:
		entry.err = err
	case err != nil:
		entry.status = StatusFailed
		entry.err = err
	default:
		entry.status = StatusSucceeded
		entry.account = account
	}
}

func (manager *Manager) snapshot(entry *job) Snapshot {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.qrImageDataURL == "" && entry.status == StatusRunning {
		if match := qrImagePattern.FindStringSubmatch(entry.logs.String()); len(match) == 2 {
			if dataURL := readSafePNGDataURL(strings.TrimSpace(match[1])); dataURL != "" {
				entry.qrImageDataURL = dataURL
				if entry.progress == "" || entry.progress == "starting" {
					entry.progress = "qr_ready"
				}
			}
		}
	}
	snapshot := Snapshot{
		ID:        entry.id,
		Provider:  entry.provider,
		Status:    entry.status,
		Logs:           entry.logs.String(),
		AuthURL:        entry.authURL,
		UserCode:       entry.userCode,
		QRImageDataURL: entry.qrImageDataURL,
		Progress:       entry.progress,
		StartedAt: entry.started,
		UpdatedAt: entry.updated,
		ExpiresAt: entry.expiresAt,
		Reauth:    entry.targetRef.IsValid(),
	}
	if entry.targetRef.IsValid() {
		snapshot.AccountRef = entry.targetRef.String()
	}
	if entry.err != nil {
		snapshot.Error = entry.err.Error()
		snapshot.FailureCode = loginFailureCode(entry.err)
	}
	if entry.account.ProviderID() != "" {
		snapshot.AccountRef = entry.account.Ref().String()
		snapshot.CLIAccountID = entry.account.CLIAccountID().Int64()
	}
	return snapshot
}

// loginFailureCode 把账号写入错误收敛为前端已认识的稳定失败码。
func loginFailureCode(err error) string {
	switch {
	case errors.Is(err, accountapp.ErrReauthenticationIdentityMismatch):
		return "reauthentication_identity_mismatch"
	case errors.Is(err, accountapp.ErrReauthenticationConflict):
		return "reauthentication_conflict"
	case errors.Is(err, accountapp.ErrReauthenticationUnsupported),
		errors.Is(err, accountapp.ErrCredentialNotFound):
		return "reauthentication_unsupported"
	case errors.Is(err, accountapp.ErrAccountNotFound):
		return "reauthentication_target_not_found"
	case errors.Is(err, accountapp.ErrInvalidReauthentication):
		return "invalid_reauthentication"
	case errors.Is(err, accountapp.ErrAccountConflict):
		return "account_conflict"
	case errors.Is(err, accountapp.ErrCLIAccountIDExhausted):
		return "cli_account_id_exhausted"
	default:
		return ""
	}
}

// logWriter 把 CLI 输出写进作业日志、提取授权链接，并自动回答站点菜单。
type logWriter struct {
	manager *Manager
	entry   *job
	input   *io.PipeWriter
}

func (writer *logWriter) Write(data []byte) (int, error) {
	text := ansiEscapePattern.ReplaceAllString(string(data), "")
	writer.entry.mu.Lock()
	writer.entry.updated = writer.manager.options.Clock()
	if writer.entry.logs.Len()+len(text) <= logLimitBytes {
		writer.entry.logs.WriteString(text)
	}
	if writer.entry.authURL == "" {
		match := loginURLPattern.FindString(text)
		if match == "" {
			match = genericAuthURLPattern.FindString(text)
		}
		if match != "" {
			writer.entry.authURL = match
			if writer.entry.progress == "" || writer.entry.progress == "starting" {
				writer.entry.progress = "auth_url_ready"
			}
		}
	}
	if writer.entry.userCode == "" && writer.entry.provider == "codex" {
		if match := deviceCodePattern.FindStringSubmatch(text); len(match) == 2 {
			writer.entry.userCode = match[1]
		}
	}
	if writer.entry.qrImageDataURL == "" {
		if match := qrImagePattern.FindStringSubmatch(writer.entry.logs.String()); len(match) == 2 {
			if dataURL := readSafePNGDataURL(strings.TrimSpace(match[1])); dataURL != "" {
				writer.entry.qrImageDataURL = dataURL
				if writer.entry.progress == "" || writer.entry.progress == "starting" {
					writer.entry.progress = "qr_ready"
				}
			}
		}
	}
	if writer.entry.progress != "submitted_code" && awaitingCodePattern.MatchString(text) {
		writer.entry.progress = "awaiting_code"
	}
	// 站点菜单只属于 CodeBuddy 家族登录：其它 Provider（agy 的登录方式菜单）
	// 由各自的 PromptRule 回答，这里再按一次回车会把选择打乱。
	shouldAnswer := !writer.entry.answered &&
		codebuddyfamilystorage.IsFamilyProvider(writer.entry.provider) &&
		siteMenuPattern.MatchString(writer.entry.logs.String()) &&
		!siteMenuAdvance.MatchString(writer.entry.logs.String())
	if shouldAnswer {
		writer.entry.answered = true
	}
	provider := writer.entry.provider
	rules := append([]PromptRule(nil), writer.entry.rules...)
	logs := writer.entry.logs.String()
	pending := make([]PromptRule, 0, len(rules))
	for _, rule := range rules {
		if rule.Pattern == nil || writer.entry.fired[rule.ID] {
			continue
		}
		if rule.Pattern.MatchString(logs) {
			writer.entry.fired[rule.ID] = true
			if rule.Progress != "" {
				writer.entry.progress = rule.Progress
			}
			pending = append(pending, rule)
		}
	}
	writer.entry.mu.Unlock()
	if shouldAnswer {
		go writer.answerSiteMenu(provider)
	}
	for _, rule := range pending {
		// 异步写：Stdout.Write 的调用方可能还没回到 Stdin.Read，同步写会死锁。
		response := []byte(rule.Response)
		go func() { _, _ = writer.input.Write(response) }()
	}
	return len(data), nil
}

// answerSiteMenu 选择站点：国内站默认第一项（直接回车），国际站下移一项再回车。
func (writer *logWriter) answerSiteMenu(provider string) {
	international := provider == "codebuddy" || provider == "workbuddy"
	if !international {
		_, _ = writer.input.Write([]byte("\r"))
		return
	}
	_, _ = writer.input.Write([]byte("\x1b[B"))
	time.Sleep(writer.manager.options.SiteMenuDownDelay)
	_, _ = writer.input.Write([]byte("\r"))
}

func newJobID() (string, error) {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return "login-" + hex.EncodeToString(buffer), nil
}

// readSafePNGDataURL 只读取体积受限且具真实 PNG 魔数的二维码图片，避免任意路径或大文件被内联。
func readSafePNGDataURL(rawPath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if cleaned == "" || !filepath.IsAbs(cleaned) || !strings.EqualFold(filepath.Ext(cleaned), ".png") {
		return ""
	}
	info, err := os.Stat(cleaned)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 8 || info.Size() > maxQRImageBytes {
		return ""
	}
	raw, err := os.ReadFile(cleaned)
	if err != nil || len(raw) <= 8 {
		return ""
	}
	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	for i, b := range pngMagic {
		if raw[i] != b {
			return ""
		}
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
}

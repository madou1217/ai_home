package providercli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	runtimeapp "github.com/madou1217/ai_home/application/accountruntime"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	codebuddyfailure "github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/upstreamfailure"
	"github.com/madou1217/ai_home/internal/runtime/accountadmission"
	"github.com/madou1217/ai_home/internal/runtime/launchselection"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/transport/http/codebuddyfamilyrelay"
)

// 原生 CodeBuddy 家族 OAuth 启动的 429 自动换号。
//
// 这里刻意不是 Gateway：CLI 仍然直接访问家族上游，只是把 CODEBUDDY_BASE_URL
// 指向本进程内的透明代理。代理在把响应字节交给 CLI 之前判断 429，用同家族另一个
// 账号的凭据重放同一请求体，因此 CLI 的 TUI、会话和输入草稿都不需要重启。
const (
	codebuddyBaseURLEnv      = "CODEBUDDY_BASE_URL"
	codebuddyChatPath        = "/chat/completions"
	autoSwitchErrorBodyLimit = 1 << 20
	autoSwitchRecentWindow   = 90 * time.Second
	autoSwitchOverviewLimit  = 200
)

var errCodeBuddyAutoSwitchProxy = errors.New("CodeBuddy 自动换号代理失败")

// AutoSwitchStore 是自动换号需要的本地账号事实端口。
//
// 方法签名只使用 application/core 类型，因此 sqliteaccount.Store 可以直接满足它，
// 不需要让 Runtime 依赖具体存储适配器。
type AutoSwitchStore interface {
	ListAccountOverviews(ctx context.Context, query accountapp.OverviewQuery) ([]accountapp.AccountOverview, error)
	GetCredentialBinding(ctx context.Context, accountRef accountcore.AccountRef) (accountapp.CredentialBinding, error)
	ListAccountStates(ctx context.Context) ([]runtimecore.AccountState, error)
	ListAccountBlocks(ctx context.Context) ([]runtimecore.AccountBlock, error)
	runtimeapp.StateStore
}

// autoSwitchAccount 是一次请求可以使用的家族账号身份。
//
// token 只存在于代理内存，不进入日志或错误文本。
type autoSwitchAccount struct {
	providerID string
	ref        accountcore.AccountRef
	displayID  string
	token      string
	uid        string
	domain     string
	weight     float64
	active     bool
	lastUsed   int64
}

// codebuddyAutoSwitchProxy 是注入给官方 CLI 的本地透明代理。
type codebuddyAutoSwitchProxy struct {
	store     AutoSwitchStore
	aiHomeDir string
	pool      []string
	// initialProviderID 是本次启动的站点；非推理路径始终按它原样透传，
	// 避免把标题/用量等旁路请求切到另一站点。
	initialProviderID string
	// initial 是启动时的账号：它的凭据由官方 CLI 自己持有并轮换，
	// 代理不覆盖 CLI 送来的身份头。
	initial  autoSwitchAccount
	client   *http.Client
	registry *runtimeapp.Registry
	// notice 只在 stderr 不是终端时写换号提示；交互 TUI 下保持沉默，
	// 否则会打断官方 CLI 的整屏渲染造成闪烁。
	notice io.Writer
	// logPath 是换号事件的落盘日志（<AIH_HOME>/logs/codebuddy-auto-switch.log）。
	logPath string
	logMu   sync.Mutex
	now     func() time.Time

	mu       sync.RWMutex
	current  autoSwitchAccount
	lastUsed map[string]int64
	// inMemory 兜底保存尚未成功持久化的冷却，避免同一账号被连续重放。
	inMemory map[string]autoSwitchCooldown
	// invalidAccounts 记录本进程期间因认证失效/额度耗尽/停用等原因不可再用的账号；
	// key 为 account.ref.String()，覆盖该账号全部模型，仅在对应恢复信号出现时解除。
	invalidAccounts map[string]autoSwitchInvalidAccount
	// blockedModels 记录本进程期间在指定模型上被永久拒绝的账号模型键（autoSwitchCooldownKey）。
	blockedModels map[string]runtimecore.FailureKind

	switchMu       sync.Mutex
	onSwitch       func(sessionevents.AccountSwitch)
	switchSequence uint64
}

type autoSwitchCooldown struct {
	until time.Time
	kind  runtimecore.FailureKind
}

// newCodeBuddyAutoSwitch 只在自动换号开启、CodeBuddy 家族 OAuth 原生直连时
// 创建代理；其它路径一律返回 nil，不改变现有启动语义。
func (runner *Runner) newCodeBuddyAutoSwitch(
	ctx context.Context,
	spec providerlaunch.LaunchSpec,
) (*codebuddyAutoSwitchProxy, error) {
	if runner == nil || runner.autoSwitchStore == nil || strings.TrimSpace(runner.aiHomeDir) == "" {
		return nil, nil
	}
	if spec.Runtime().Kind() != providerlaunch.RuntimeKindDirectProcess ||
		spec.Projection().Mode() != providerlaunch.ProjectionModeFakeHome ||
		!strings.EqualFold(strings.TrimSpace(spec.Credential().Kind()), "oauth") {
		return nil, nil
	}
	providerID := strings.ToLower(strings.TrimSpace(spec.ProviderID()))
	if !codebuddyAutoSwitchProvider(providerID) {
		return nil, nil
	}
	if !codebuddyAutoSwitchEnabled(ctx, runner.aiHomeDir) {
		return nil, nil
	}
	initial := codebuddyAutoSwitchAccountFromSpec(spec)
	if strings.TrimSpace(initial.token) == "" {
		return nil, errors.New("账号凭据没有可用的 access token")
	}
	registry, err := runtimeapp.NewRegistryWithStore(ctx, time.Now, runner.autoSwitchStore)
	if err != nil {
		// 持久化冷却不可读时仍然允许本次会话内换号；只是重启后需要重新观察 429。
		registry, err = runtimeapp.NewRegistry(time.Now)
		if err != nil {
			return nil, err
		}
	}
	return &codebuddyAutoSwitchProxy{
		store:             runner.autoSwitchStore,
		aiHomeDir:         runner.aiHomeDir,
		pool:              launchselection.ProviderPool(providerID),
		initialProviderID: providerID,
		initial:           initial,
		client:            runner.httpClient,
		registry:          registry,
		notice:            autoSwitchNoticeWriter(runner.stderr),
		logPath:           autoSwitchLogPath(runner.aiHomeDir),
		now:               time.Now,
		current:           initial,
		lastUsed:          map[string]int64{initial.ref.String(): time.Now().UnixMilli()},
		inMemory:          make(map[string]autoSwitchCooldown),
		invalidAccounts:   make(map[string]autoSwitchInvalidAccount),
		blockedModels:     make(map[string]runtimecore.FailureKind),
	}, nil
}

// codebuddyAutoSwitchProvider 限定为共享会话的 CodeBuddy CLI 家族
// （codebuddy + codebuddycn），不包含桌面端 WorkBuddy。
func codebuddyAutoSwitchProvider(providerID string) bool {
	for _, member := range launchselection.ProviderPool("codebuddy") {
		if member == providerID {
			return true
		}
	}
	return false
}

// codebuddyAutoSwitchEnabled 读取 config:usage 的 auto_switch。
// 读取失败按关闭处理：不能因为设置读取问题阻断官方 CLI 启动。
func codebuddyAutoSwitchEnabled(ctx context.Context, aiHomeDir string) bool {
	databasePath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return false
	}
	raw, found, err := appstate.ReadKV(ctx, databasePath, appstate.KeyUsageConfig)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return false
	}
	var config struct {
		AutoSwitch bool `json:"auto_switch"`
	}
	if json.Unmarshal([]byte(raw), &config) != nil {
		return false
	}
	return config.AutoSwitch
}

func codebuddyAutoSwitchAccountFromSpec(spec providerlaunch.LaunchSpec) autoSwitchAccount {
	credential := spec.RevealCredential()
	token, _ := codebuddyfamilyrelay.AccessTokenFromCredential(credential)
	return autoSwitchAccount{
		providerID: strings.ToLower(strings.TrimSpace(spec.ProviderID())),
		ref:        spec.AccountRef(),
		displayID:  spec.CLIAccountID().String(),
		token:      token,
		uid:        codebuddyfamilyrelay.UserIDFromCredential(credential),
		domain:     codebuddyfamilyrelay.DomainFromCredential(credential),
	}
}

// ServeHTTP 对推理请求做限流冷却与账号失效自动换号；其它路径按当前账号原样透传。
func (proxy *codebuddyAutoSwitchProxy) ServeHTTP(writer http.ResponseWriter, incoming *http.Request) {
	if proxy == nil || incoming == nil {
		http.Error(writer, "invalid proxy request", http.StatusBadRequest)
		return
	}
	body, err := readReplayableBody(incoming)
	if err != nil {
		writeProxyError(writer, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	if !codebuddyAutoSwitchChatPath(incoming.URL.Path) {
		// 非推理请求（标题、用量、刷新等）保持在原站点原样透传，
		// 不替换账号身份，避免把旁路能力切到另一个站点。
		response, forwardErr := proxy.forwardPassthrough(incoming.Context(), incoming, body)
		if forwardErr != nil {
			writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
			return
		}
		writeForwardResponse(writer, response)
		return
	}
	proxy.serveChat(incoming, body, writer)
}

func (proxy *codebuddyAutoSwitchProxy) serveChat(
	incoming *http.Request,
	body []byte,
	writer http.ResponseWriter,
) {
	ctx := incoming.Context()
	model := codebuddyRequestModel(body)
	retriedRefreshed := make(map[accountcore.AccountRef]bool)
	triedTransient := make(map[accountcore.AccountRef]bool)
	var overrideAccount *autoSwitchAccount
	forceProxyToken := false

	for {
		if ctx.Err() != nil {
			return
		}
		var (
			account        autoSwitchAccount
			useProxyToken  = forceProxyToken
			selectedStatus int
		)
		if overrideAccount != nil {
			account = *overrideAccount
			overrideAccount = nil
			forceProxyToken = false
		} else {
			forceProxyToken = false
			account, selectedStatus = proxy.prepareAttemptAccount(ctx, model, triedTransient)
			if ctx.Err() != nil {
				return
			}
			if selectedStatus != 0 {
				writeProxyError(writer, selectedStatus, "no healthy CodeBuddy accounts available")
				return
			}
		}

		sentToken := proxy.sentTokenForRequest(incoming, account, useProxyToken)
		response, err := proxy.forwardWithAccount(ctx, incoming, body, account, useProxyToken)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			proxy.logf("自动换号代理转发失败（%s #%s）: %v", account.providerID, account.displayID, err)
			triedTransient[account.ref] = true
			proxy.recordCooldown(account, model, runtimecore.FailureUpstreamUnavailable, proxy.now().Add(runtimecore.GuessedCooldown))
			if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, "请求异常自动换号", triedTransient); waitErr != nil {
				return
			} else if retry {
				continue
			}
			writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
			return
		}
		if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
			proxy.recordSuccess(account, model)
			writeForwardResponse(writer, response)
			return
		}
		limitedBody, readErr := io.ReadAll(io.LimitReader(response.Body, autoSwitchErrorBodyLimit))
		_ = response.Body.Close()
		if readErr != nil {
			limitedBody = nil
		}
		observedAt := proxy.now()
		classification, classifyErr := codebuddyfailure.ObserveHTTP(
			response.StatusCode,
			response.Header,
			limitedBody,
			observedAt,
		)
		if classifyErr != nil {
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		}
		kind := classification.Kind()
		if isAutoSwitchCredentialFailure(kind) && !retriedRefreshed[account.ref] {
			if refreshed, changed := proxy.reloadAccountCredentialIfChanged(ctx, account, sentToken); changed {
				retriedRefreshed[account.ref] = true
				overrideAccount = &refreshed
				forceProxyToken = true
				continue
			}
		}

		action := classifyAutoSwitchOutcome(kind, model)
		switch action {
		case autoSwitchActionNone:
			// 边缘拒绝、渠道校验等非账号级错误：原样交给 CLI。
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		case autoSwitchActionInvalidateAccount:
			proxy.recordInvalidAccount(account, sentToken, kind, observedAt)
			if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, fmt.Sprintf("账号失效自动换号（%s）", kind), triedTransient); waitErr != nil {
				return
			} else if retry {
				continue
			}
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		case autoSwitchActionBlockModel:
			proxy.recordBlockedModel(account, model, kind, observedAt)
			if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, fmt.Sprintf("模型不可用自动换号（%s）", kind), triedTransient); waitErr != nil {
				return
			} else if retry {
				continue
			}
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		case autoSwitchActionRateLimit:
			until := proxy.rateLimitUntil(limitedBody, classification, observedAt)
			proxy.recordCooldown(account, model, kind, until)
			if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, "429 自动换号", triedTransient); waitErr != nil {
				return
			} else if retry {
				continue
			}
			// 没有其它可用账号，也没有可等待的恢复时刻：把原始 429 交给 CLI。
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		case autoSwitchActionTransientCooldown:
			until := observedAt.Add(runtimecore.GuessedCooldown)
			if retryAfter := classification.RetryAfter(); retryAfter > 0 {
				until = observedAt.Add(retryAfter)
			}
			triedTransient[account.ref] = true
			proxy.recordCooldown(account, model, kind, until)
			if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, fmt.Sprintf("上游异常自动换号（%s）", kind), triedTransient); waitErr != nil {
				return
			} else if retry {
				continue
			}
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		default:
			writeAutoSwitchBufferedResponse(writer, response, limitedBody)
			return
		}
	}
}

// switchOrWaitAfterFailure 尝试切换到下一个非排除的高优先级健康账号；若所有剩余候选仅处于可等待的限流冷却中则等待恢复。
func (proxy *codebuddyAutoSwitchProxy) switchOrWaitAfterFailure(
	ctx context.Context,
	failedAccount autoSwitchAccount,
	model string,
	reason string,
	triedTransient map[accountcore.AccountRef]bool,
) (bool, error) {
	next, switched, earliest := proxy.nextAccount(ctx, failedAccount.ref, model, triedTransient)
	if switched && next.ref != failedAccount.ref {
		proxy.logf(
			"%s：%s #%s → %s #%s（模型 %s）",
			reason,
			failedAccount.providerID,
			failedAccount.displayID,
			next.providerID,
			next.displayID,
			autoSwitchModelLabel(model),
		)
		return true, nil
	}
	if next.ref != "" && next.ref != failedAccount.ref {
		return true, nil
	}
	if !earliest.IsZero() {
		proxy.logf(
			"CodeBuddy 家族账号均在限流冷却中，等待至 %s 后重试",
			earliest.Local().Format("01-02 15:04:05"),
		)
		if err := proxy.waitUntil(ctx, earliest); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (proxy *codebuddyAutoSwitchProxy) currentAccount() autoSwitchAccount {
	proxy.mu.RLock()
	defer proxy.mu.RUnlock()
	return proxy.current
}

// forwardPassthrough 用本次启动的站点原样转发非推理请求，
// 保留 CLI 自己的 Authorization 与站点根，不参与换号。
func (proxy *codebuddyAutoSwitchProxy) forwardPassthrough(
	ctx context.Context,
	incoming *http.Request,
	body []byte,
) (*http.Response, error) {
	base, found := codebuddyfamilyrelay.InferenceBaseURL(proxy.initialProviderID)
	if !found {
		return nil, fmt.Errorf("%w: 未注册的家族 Provider %s", errCodeBuddyAutoSwitchProxy, proxy.initialProviderID)
	}
	target, err := autoSwitchTargetURL(base, incoming.URL.Path)
	if err != nil {
		return nil, err
	}
	request, err := newForwardRequest(ctx, incoming, target, body)
	if err != nil {
		return nil, err
	}
	return proxy.client.Do(request)
}

// forwardWithAccount 用指定账号重建上游请求；请求体和会话头保持 CLI 原样。
func (proxy *codebuddyAutoSwitchProxy) forwardWithAccount(
	ctx context.Context,
	incoming *http.Request,
	body []byte,
	account autoSwitchAccount,
	forceProxyToken bool,
) (*http.Response, error) {
	base, found := codebuddyfamilyrelay.InferenceBaseURL(account.providerID)
	if !found {
		return nil, fmt.Errorf("%w: 未注册的家族 Provider %s", errCodeBuddyAutoSwitchProxy, account.providerID)
	}
	target, err := autoSwitchTargetURL(base, incoming.URL.Path)
	if err != nil {
		return nil, err
	}
	request, err := newForwardRequest(ctx, incoming, target, body)
	if err != nil {
		return nil, err
	}
	// 让 Transport 自行协商 gzip 并透明解压：429/401/403/5xx 信封必须可读才能判定是否换号。
	// 若把 CLI 的 Accept-Encoding: gzip 原样转发，传输层不会解压，正文不可解析。
	request.Header.Del("Accept-Encoding")
	if !forceProxyToken && proxy.isInitialAccount(account) && strings.TrimSpace(incoming.Header.Get("Authorization")) != "" {
		// 启动账号的凭据由官方 CLI 自己刷新：沿用它在本次请求里刚送来的身份，
		// 否则代理缓存的旧 token 会覆盖 CLI 刚轮换的一代。
	} else {
		request.Header.Set("Authorization", "Bearer "+account.token)
		if strings.TrimSpace(account.uid) != "" {
			request.Header.Set(codebuddyfamilyrelay.UserIDHeader, account.uid)
		} else {
			request.Header.Del(codebuddyfamilyrelay.UserIDHeader)
		}
		if strings.TrimSpace(account.domain) != "" {
			request.Header.Set(codebuddyfamilyrelay.DomainHeader, account.domain)
		} else {
			request.Header.Del(codebuddyfamilyrelay.DomainHeader)
		}
	}
	for name, value := range codebuddyfamilyrelay.IdentityHeaders(account.providerID, account.uid, account.domain) {
		if strings.TrimSpace(request.Header.Get(name)) == "" {
			request.Header.Set(name, value)
		}
	}
	for name, value := range codebuddyfamilyrelay.ConversationHeaders(proxy.now()) {
		if strings.TrimSpace(request.Header.Get(name)) == "" {
			request.Header.Set(name, value)
		}
	}
	return proxy.client.Do(request)
}

func (proxy *codebuddyAutoSwitchProxy) sentTokenForRequest(
	incoming *http.Request,
	account autoSwitchAccount,
	forceProxyToken bool,
) string {
	if !forceProxyToken && proxy.isInitialAccount(account) {
		if headerToken := extractBearerToken(incoming.Header.Get("Authorization")); headerToken != "" {
			return headerToken
		}
	}
	return strings.TrimSpace(account.token)
}

func extractBearerToken(headerValue string) string {
	trimmed := strings.TrimSpace(headerValue)
	if len(trimmed) < 7 || !strings.EqualFold(trimmed[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(trimmed[7:])
}

// nextAccount 返回下一个优先级最高的健康账号；若没有健康账号则返回最早限流冷却到期时间。
func (proxy *codebuddyAutoSwitchProxy) nextAccount(
	ctx context.Context,
	failedRef accountcore.AccountRef,
	model string,
	excluded map[accountcore.AccountRef]bool,
) (autoSwitchAccount, bool, time.Time) {
	proxy.switchMu.Lock()
	defer proxy.switchMu.Unlock()
	now := proxy.now()
	if current := proxy.currentAccount(); current.ref != "" && current.ref != failedRef &&
		!excluded[current.ref] &&
		!proxy.accountUnavailable(ctx, current.ref, model, now) {
		return current, false, time.Time{}
	}
	usable, earliest, err := proxy.loadCandidates(ctx, model, now, excluded)
	if err != nil {
		proxy.logf("读取自动换号候选失败: %v", err)
		return autoSwitchAccount{}, false, time.Time{}
	}
	if len(usable) == 0 {
		return autoSwitchAccount{}, false, earliest
	}
	sort.SliceStable(usable, func(left, right int) bool {
		a, b := usable[left], usable[right]
		aWeight := autoSwitchAdjustedWeight(a, now)
		bWeight := autoSwitchAdjustedWeight(b, now)
		if aWeight != bWeight {
			return aWeight > bWeight
		}
		if a.lastUsed != b.lastUsed {
			return a.lastUsed < b.lastUsed
		}
		ai, aErr := strconv.Atoi(strings.TrimSpace(a.displayID))
		bi, bErr := strconv.Atoi(strings.TrimSpace(b.displayID))
		if aErr == nil && bErr == nil && ai != bi {
			return ai < bi
		}
		if a.displayID != b.displayID {
			return a.displayID < b.displayID
		}
		return a.ref.String() < b.ref.String()
	})
	chosen := usable[0]
	proxy.mu.Lock()
	previous := proxy.current
	proxy.current = chosen
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[chosen.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	proxy.announceAccountSwitch(previous, chosen, model)
	return chosen, true, time.Time{}
}

func (proxy *codebuddyAutoSwitchProxy) loadCandidateContext(
	ctx context.Context,
) (map[string]bool, map[string]runtimecore.AccountState, map[string][]runtimecore.AccountBlock, error) {
	states, err := proxy.store.ListAccountStates(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	blocks, err := proxy.store.ListAccountBlocks(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	stateByRef := make(map[string]runtimecore.AccountState, len(states))
	for _, state := range states {
		stateByRef[state.AccountRef().String()] = state
	}
	blocksByRef := make(map[string][]runtimecore.AccountBlock, len(blocks))
	for _, block := range blocks {
		key := block.AccountRef().String()
		blocksByRef[key] = append(blocksByRef[key], block)
	}
	pool := make(map[string]bool, len(proxy.pool))
	for _, providerID := range proxy.pool {
		pool[providerID] = true
	}
	return pool, stateByRef, blocksByRef, nil
}

func (proxy *codebuddyAutoSwitchProxy) loadCandidates(
	ctx context.Context,
	model string,
	now time.Time,
	excluded map[accountcore.AccountRef]bool,
) ([]autoSwitchAccount, time.Time, error) {
	pool, stateByRef, blocksByRef, err := proxy.loadCandidateContext(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}

	usable := make([]autoSwitchAccount, 0, 8)
	var earliest time.Time
	after := accountcore.AccountRef("")
	for {
		query, queryErr := accountapp.NewOverviewQuery(after, autoSwitchOverviewLimit)
		if queryErr != nil {
			return nil, time.Time{}, queryErr
		}
		rows, listErr := proxy.store.ListAccountOverviews(ctx, query)
		if listErr != nil {
			return nil, time.Time{}, listErr
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			if excluded[row.Account().Ref()] {
				continue
			}
			if candidate, cooldown, waitable, ok := proxy.evaluateOverview(ctx, row, pool, stateByRef, blocksByRef, model, now); ok {
				if cooldown.After(now) {
					if waitable && (earliest.IsZero() || cooldown.Before(earliest)) {
						earliest = cooldown
					}
					continue
				}
				usable = append(usable, candidate)
			}
		}
		if len(rows) < autoSwitchOverviewLimit {
			break
		}
		next := rows[len(rows)-1].Account().Ref()
		if next == after {
			break
		}
		after = next
	}
	return usable, earliest, nil
}

// evaluateOverview 返回候选、冷却到期时间、是否为可等待的限流冷却以及是否仍可参与调度。
// ok=false 表示账号永久不可用（认证失效、额度耗尽、策略阻塞等），不参与等待。
func (proxy *codebuddyAutoSwitchProxy) evaluateOverview(
	ctx context.Context,
	row accountapp.AccountOverview,
	pool map[string]bool,
	stateByRef map[string]runtimecore.AccountState,
	blocksByRef map[string][]runtimecore.AccountBlock,
	model string,
	now time.Time,
) (autoSwitchAccount, time.Time, bool, bool) {
	candidate, cooldown, waitable, ok := proxy.evaluateStoreOverview(ctx, row, pool, stateByRef, blocksByRef, model, now)
	if !ok {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	cooldownKey := autoSwitchCooldownKey(candidate.ref, model)
	proxy.mu.RLock()
	inMemCooldown := proxy.inMemory[cooldownKey]
	invalidEntry, hasInvalidEntry := proxy.invalidAccounts[candidate.ref.String()]
	_, modelBlocked := proxy.blockedModels[cooldownKey]
	proxy.mu.RUnlock()
	if inMemCooldown.until.After(now) {
		if inMemCooldown.until.After(cooldown) {
			cooldown = inMemCooldown.until
		}
		if inMemCooldown.kind == runtimecore.FailureRateLimited || inMemCooldown.kind == "" {
			waitable = true
		}
	}
	if hasInvalidEntry {
		if proxy.shouldClearInvalidAccount(invalidEntry, row, candidate.token) {
			proxy.clearInvalidAccountIfMatches(candidate.ref, invalidEntry)
		} else {
			return autoSwitchAccount{}, time.Time{}, false, false
		}
	}
	if modelBlocked {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	return candidate, cooldown, waitable, true
}

func (proxy *codebuddyAutoSwitchProxy) evaluateStoreOverview(
	ctx context.Context,
	row accountapp.AccountOverview,
	pool map[string]bool,
	stateByRef map[string]runtimecore.AccountState,
	blocksByRef map[string][]runtimecore.AccountBlock,
	model string,
	now time.Time,
) (autoSwitchAccount, time.Time, bool, bool) {
	account := row.Account()
	providerID := strings.ToLower(strings.TrimSpace(account.ProviderID()))
	if !pool[providerID] || !account.Enabled() || !row.HasCredential() {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	if !strings.EqualFold(strings.TrimSpace(row.AuthKind()), "oauth") {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	binding, err := proxy.store.GetCredentialBinding(ctx, account.Ref())
	if err != nil || !binding.IsValid() ||
		binding.ProviderID() != providerID || binding.AccountRef() != account.Ref() {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	native, ok := binding.Credential().(*accountcore.NativeCredential)
	if !ok || !strings.EqualFold(native.AuthKind(), "oauth") {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	token, err := codebuddyfamilyrelay.AccessTokenFromCredential(binding.Credential())
	if err != nil || strings.TrimSpace(token) == "" {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	domain := codebuddyfamilyrelay.DomainFromCredential(binding.Credential())
	if strings.TrimSpace(domain) == "" {
		if base, found := codebuddyfamilyrelay.InferenceBaseURL(providerID); found {
			if parsed, parseErr := url.Parse(base); parseErr == nil {
				domain = parsed.Hostname()
			}
		}
	}
	candidate := autoSwitchAccount{
		providerID: providerID,
		ref:        account.Ref(),
		displayID:  account.CLIAccountID().String(),
		token:      strings.TrimSpace(token),
		uid:        codebuddyfamilyrelay.UserIDFromCredential(binding.Credential()),
		domain:     strings.TrimSpace(domain),
		weight:     autoSwitchBaseWeight(row),
	}
	candidate.active = accountadmission.Active(proxy.aiHomeDir, providerID, account.Ref().String())
	proxy.mu.RLock()
	candidate.lastUsed = proxy.lastUsed[account.Ref().String()]
	proxy.mu.RUnlock()

	var cooldown time.Time
	waitable := false
	permanent := false
	addCooldown := func(until time.Time, allowWait bool) {
		if until.After(cooldown) {
			cooldown = until
		}
		if allowWait && until.After(now) {
			waitable = true
		}
	}

	if state, found := stateByRef[account.Ref().String()]; found {
		status := state.DeriveStatus(now)
		if !status.IsHealthy() {
			switch status.Status() {
			case "rate_limited", "overloaded", "service_unavailable", "upstream_error", "transient_network", "cooling_down":
				addCooldown(status.Until(), status.Status() == "rate_limited" || status.Status() == "cooling_down")
			default:
				permanent = true
			}
		}
	}
	for _, block := range blocksByRef[account.Ref().String()] {
		if !block.Until().After(now) {
			continue
		}
		switch block.Kind() {
		case runtimecore.FailureQuotaExhausted,
			runtimecore.FailureBillingBlocked,
			runtimecore.FailurePermissionDenied,
			runtimecore.FailureWorkspaceDeactivated,
			runtimecore.FailureReauthenticationRequired,
			runtimecore.FailureCredentialRejected,
			runtimecore.FailureStaticCredentialRejected,
			runtimecore.FailureModelUnsupported,
			runtimecore.FailureRegionUnsupported:
			permanent = true
		default:
			addCooldown(block.Until(), block.Kind() == runtimecore.FailureRateLimited)
		}
	}
	if quota, found := row.QuotaState(); found && strings.EqualFold(quota.Status(), "exhausted") {
		permanent = true
	}
	if strings.TrimSpace(model) != "" && proxy.registry != nil {
		if route, routeErr := runtimecore.NewModelRoute(account.Ref(), model); routeErr == nil {
			eligibility, eligibilityErr := proxy.registry.CheckEligibility(ctx, route)
			if eligibilityErr == nil {
				switch eligibility.Status() {
				case runtimecore.EligibilityModelCooldown:
					addCooldown(eligibility.RetryAt(), eligibility.FailureKind() == runtimecore.FailureRateLimited)
				case runtimecore.EligibilityAvailable:
				default:
					permanent = true
				}
			}
		}
	}
	if permanent {
		return autoSwitchAccount{}, time.Time{}, false, false
	}
	return candidate, cooldown, waitable, true
}

// recordCooldown 把本次 429 或瞬态异常写入模型级运行态，同时保留真实恢复时刻用于等待。
func (proxy *codebuddyAutoSwitchProxy) recordCooldown(
	account autoSwitchAccount,
	model string,
	kind runtimecore.FailureKind,
	until time.Time,
) {
	now := proxy.now()
	if !until.After(now) {
		until = now.Add(runtimecore.GuessedCooldown)
	}
	persistWait := until.Sub(now)
	if persistWait > runtimecore.MaxCooldownHint {
		// 领域只允许 24h 的 cooldown 提示；真实的更长恢复时刻仍用于本进程等待。
		persistWait = runtimecore.MaxCooldownHint
	}
	if proxy.registry != nil {
		if route, err := runtimecore.NewModelRoute(account.ref, model); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			transition, recordErr := proxy.registry.RecordFailure(ctx, route, kind, persistWait)
			cancel()
			if recordErr == nil && transition.CoolingDown() && transition.CooldownUntil().After(until) {
				until = transition.CooldownUntil()
			}
		}
	}
	proxy.mu.Lock()
	if proxy.inMemory == nil {
		proxy.inMemory = make(map[string]autoSwitchCooldown)
	}
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.inMemory[autoSwitchCooldownKey(account.ref, model)] = autoSwitchCooldown{until: until, kind: kind}
	proxy.lastUsed[account.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
}

func (proxy *codebuddyAutoSwitchProxy) recordSuccess(account autoSwitchAccount, model string) {
	now := proxy.now()
	proxy.mu.Lock()
	delete(proxy.invalidAccounts, account.ref.String())
	delete(proxy.blockedModels, autoSwitchCooldownKey(account.ref, model))
	delete(proxy.inMemory, autoSwitchCooldownKey(account.ref, model))
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[account.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	if proxy.registry == nil {
		return
	}
	route, err := runtimecore.NewModelRoute(account.ref, model)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = proxy.registry.RecordSuccess(ctx, route, now)
}

func (proxy *codebuddyAutoSwitchProxy) rateLimitUntil(
	body []byte,
	classification interface {
		RetryAfter() time.Duration
	},
	observedAt time.Time,
) time.Time {
	until := autoSwitchResetAt(body)
	if retryAfter := classification.RetryAfter(); retryAfter > 0 {
		candidate := observedAt.Add(retryAfter)
		if candidate.After(until) {
			until = candidate
		}
	}
	if !until.After(observedAt) {
		until = observedAt.Add(runtimecore.GuessedCooldown)
	}
	return until
}

func (proxy *codebuddyAutoSwitchProxy) waitUntil(ctx context.Context, until time.Time) error {
	wait := until.Sub(proxy.now())
	if wait < time.Second {
		wait = time.Second
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (proxy *codebuddyAutoSwitchProxy) isInitialAccount(account autoSwitchAccount) bool {
	return account.ref == proxy.initial.ref &&
		strings.EqualFold(account.providerID, proxy.initial.providerID)
}

func (proxy *codebuddyAutoSwitchProxy) logf(format string, args ...any) {
	if proxy == nil {
		return
	}
	message := fmt.Sprintf(format, args...)
	if proxy.notice != nil {
		_, _ = fmt.Fprintf(proxy.notice, "[aih] %s\n", message)
	}
	proxy.appendLogLine(message)
}

// appendLogLine 把换号事件追加到落盘日志；失败不影响换号本身。
func (proxy *codebuddyAutoSwitchProxy) appendLogLine(message string) {
	if proxy == nil || proxy.logPath == "" {
		return
	}
	proxy.logMu.Lock()
	defer proxy.logMu.Unlock()
	file, err := os.OpenFile(proxy.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = fmt.Fprintf(
		file,
		"%s [pid %d] %s\n",
		proxy.now().Format("2006-01-02 15:04:05"),
		os.Getpid(),
		message,
	)
}

// autoSwitchLogPath 返回换号日志路径；目录不可创建时返回空串（只落内存）。
func autoSwitchLogPath(aiHomeDir string) string {
	directory := filepath.Join(aiHomeDir, "logs")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return ""
	}
	return filepath.Join(directory, "codebuddy-auto-switch.log")
}

// autoSwitchNoticeWriter 只在 stderr 不是终端时保留提示输出。
//
// 官方 CLI 是整屏重绘的 TUI：在它拥有终端时往 stderr 写一行，会打断渲染并
// 造成可感知的闪烁，因此交互模式一律沉默，事件只进日志文件。
func autoSwitchNoticeWriter(writer io.Writer) io.Writer {
	if writer == nil || autoSwitchWriterIsTerminal(writer) {
		return nil
	}
	return writer
}

func autoSwitchWriterIsTerminal(writer io.Writer) bool {
	for writer != nil {
		if fd, ok := writer.(interface{ Fd() uintptr }); ok {
			return term.IsTerminal(int(fd.Fd()))
		}
		unwrapper, ok := writer.(interface{ Unwrap() io.Writer })
		if !ok {
			return false
		}
		writer = unwrapper.Unwrap()
	}
	return false
}

func autoSwitchAdjustedWeight(account autoSwitchAccount, now time.Time) float64 {
	weight := account.weight
	if weight <= 0 {
		weight = 45
	}
	if account.active {
		weight *= 0.3
	}
	if account.lastUsed > 0 && now.UnixMilli()-account.lastUsed < autoSwitchRecentWindow.Milliseconds() {
		weight *= 0.6
	}
	return weight
}

func autoSwitchBaseWeight(row accountapp.AccountOverview) float64 {
	quota, found := row.QuotaState()
	if !found || !quota.HasNumericRemaining() {
		return 45
	}
	remaining := float64(quota.RemainingBPS()) / 100
	if remaining < 0 {
		remaining = 0
	}
	if remaining > 100 {
		remaining = 100
	}
	return 50 + remaining
}

func autoSwitchCooldownKey(ref accountcore.AccountRef, model string) string {
	return ref.String() + "\x00" + strings.TrimSpace(model)
}

func autoSwitchModelLabel(model string) string {
	if strings.TrimSpace(model) == "" {
		return "(未声明)"
	}
	return model
}

func autoSwitchResetAt(body []byte) time.Time {
	var payload struct {
		ResetAt *float64 `json:"resetAt"`
		Extra   struct {
			ResetAt *float64 `json:"resetAt"`
		} `json:"extra"`
	}
	best := int64(0)
	if json.Unmarshal(body, &payload) == nil {
		best = autoSwitchEpochMS(payload.ResetAt, payload.Extra.ResetAt)
	}
	if textMS := codebuddyfailure.ParseResetAtTimestampMS(string(body), false); textMS > best {
		best = textMS
	}
	if best <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(best)
}

func autoSwitchEpochMS(values ...*float64) int64 {
	best := int64(0)
	for _, value := range values {
		if value == nil {
			continue
		}
		ms := int64(*value)
		if ms <= 0 {
			continue
		}
		if ms < 1_000_000_000_000 {
			ms *= 1000
		}
		if ms > best {
			best = ms
		}
	}
	return best
}

func autoSwitchTargetURL(base string, incomingPath string) (*url.URL, error) {
	root := strings.TrimSuffix(strings.TrimSpace(base), "/")
	if root == "" {
		return nil, errors.New("上游地址为空")
	}
	if codebuddyAutoSwitchChatPath(incomingPath) &&
		!strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(incomingPath), "/"), "v2/") {
		root += "/v2"
	}
	return url.Parse(root)
}

func codebuddyAutoSwitchChatPath(path string) bool {
	normalized := strings.TrimSuffix(strings.TrimSpace(path), "/")
	return normalized == codebuddyChatPath || strings.HasSuffix(normalized, codebuddyChatPath)
}

func codebuddyRequestModel(body []byte) string {
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

func writeAutoSwitchBufferedResponse(
	writer http.ResponseWriter,
	response *http.Response,
	body []byte,
) {
	removeHopByHopHeaders(response.Header)
	copyHeaders(writer.Header(), response.Header)
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	writer.WriteHeader(response.StatusCode)
	if len(body) > 0 {
		_, _ = writer.Write(body)
	}
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
	}
}

// runNativeDirectProcess 在需要自动换号时启动本地代理，并让官方 CLI 的
// CODEBUDDY_BASE_URL 指向它；代理生命周期与前台 CLI 完全一致。
func (runner *Runner) runNativeDirectProcess(
	ctx context.Context,
	providerID string,
	path string,
	arguments []string,
	environment []string,
	proxy *codebuddyAutoSwitchProxy,
) error {
	if proxy == nil {
		return runner.runPreparedProviderProcess(ctx, providerID, path, arguments, environment)
	}
	stopSwitchEvents := proxy.startSwitchEvents(ctx, environment)
	defer stopSwitchEvents()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		// 自动换号是增强能力，代理起不来时仍按原样启动 CLI。
		_, _ = fmt.Fprintf(runner.stderr, "[aih] 自动换号代理启动失败，按原样启动: %v\n", err)
		return runner.runPreparedProviderProcess(ctx, providerID, path, arguments, environment)
	}
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	serverDone := make(chan error, 1)
	go func() {
		serveErr := server.Serve(listener)
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		serverDone <- serveErr
		close(serverDone)
	}()

	proxyURL := "http://" + listener.Addr().String()
	environment = setEnvironmentValue(environment, codebuddyBaseURLEnv, proxyURL)
	// runProviderProcess 会再次应用 extraEnv/extraUnsetEnv：把代理地址放进
	// extraEnv 并确保不被出口清理掉，避免投影/出口环境最后覆盖它。
	clone := *runner
	clone.extraEnv = make(map[string]string, len(runner.extraEnv)+1)
	for name, value := range runner.extraEnv {
		clone.extraEnv[name] = value
	}
	clone.extraEnv[codebuddyBaseURLEnv] = proxyURL
	clone.extraUnsetEnv = removeEnvironmentName(runner.extraUnsetEnv, codebuddyBaseURLEnv)

	processCtx, cancelProcess := context.WithCancel(ctx)
	defer cancelProcess()
	processDone := make(chan error, 1)
	go func() {
		processDone <- clone.runPreparedProviderProcess(
			processCtx,
			providerID,
			path,
			arguments,
			environment,
		)
	}()
	select {
	case err := <-processDone:
		shutdownHTTPServer(server)
		<-serverDone
		return err
	case err := <-serverDone:
		cancelProcess()
		<-processDone
		if err == nil {
			return errCodeBuddyAutoSwitchProxy
		}
		return err
	case <-ctx.Done():
		cancelProcess()
		shutdownHTTPServer(server)
		<-serverDone
		<-processDone
		return ctx.Err()
	}
}

func removeEnvironmentName(environment []string, name string) []string {
	normalized := strings.ToUpper(strings.TrimSpace(name))
	result := make([]string, 0, len(environment))
	for _, entry := range environment {
		entryName, _, found := strings.Cut(entry, "=")
		if found && strings.ToUpper(strings.TrimSpace(entryName)) == normalized {
			continue
		}
		result = append(result, entry)
	}
	return result
}

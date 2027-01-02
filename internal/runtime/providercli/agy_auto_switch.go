package providercli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	runtimeapp "github.com/madou1217/ai_home/application/accountruntime"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/agy"
	"github.com/madou1217/ai_home/internal/adapters/agy/codeassist"
	"github.com/madou1217/ai_home/internal/runtime/accountadmission"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/launchselection"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

type agyCredentialBindingResolver interface {
	ResolveCredentialBinding(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (accountapp.CredentialBinding, error)
}

type agyCachedProject struct {
	project   string
	expiresAt time.Time
}

type agyProjectLoadError struct {
	statusCode int
	header     http.Header
	body       []byte
}

func (e *agyProjectLoadError) Error() string {
	return fmt.Sprintf("agy loadCodeAssist HTTP %d", e.statusCode)
}

// agyAutoSwitchProxy intercepts CLOUD_CODE_URL traffic from the official agy CLI
// and transparently switches healthy OAuth accounts without restarting the TUI.
type agyAutoSwitchProxy struct {
	store                 AutoSwitchStore
	credentials           CredentialRefresher
	aiHomeDir             string
	upstreamOrigin        *url.URL
	pool                  map[string]bool
	initial               agyAutoSwitchAccount
	defaultClient         *http.Client
	registry              *runtimeapp.Registry
	remainingThresholdBPS int
	notice                io.Writer
	logPath               string
	logMu                 sync.Mutex
	now                   func() time.Time

	mu              sync.RWMutex
	current         agyAutoSwitchAccount
	lastUsed        map[string]int64
	inMemory        map[string]autoSwitchCooldown
	invalidAccounts map[string]agyInvalidAccount
	blockedModels   map[string]runtimecore.FailureKind
	projects        map[string]agyCachedProject

	egressMu         sync.Mutex
	egressClients    map[string]*http.Client
	egressTransports []*http.Transport

	refreshMu sync.Mutex

	switchMu       sync.Mutex
	onSwitch       func(sessionevents.AccountSwitch)
	switchSequence uint64
	manualCore     manualControlCore
}

func (runner *Runner) newAgyAutoSwitch(
	ctx context.Context,
	spec providerlaunch.LaunchSpec,
	environment []string,
) (*agyAutoSwitchProxy, error) {
	cfg := readAutoSwitchUsageConfig(ctx, runner.aiHomeDir)
	if !cfg.Enabled {
		return nil, nil
	}
	origin, err := agyUpstreamOrigin(environment)
	if err != nil {
		return nil, err
	}
	initial, err := agyAutoSwitchAccountFromSpec(spec)
	if err != nil {
		return nil, err
	}
	registry, regErr := runtimeapp.NewRegistryWithStore(ctx, time.Now, runner.autoSwitchStore)
	if regErr != nil {
		registry, err = runtimeapp.NewRegistry(time.Now)
		if err != nil {
			return nil, err
		}
	}
	pool := make(map[string]bool)
	for _, member := range launchselection.ProviderPool(agy.ProviderID) {
		pool[strings.ToLower(strings.TrimSpace(member))] = true
	}
	if len(pool) == 0 {
		pool[agy.ProviderID] = true
	}
	return &agyAutoSwitchProxy{
		store:                 runner.autoSwitchStore,
		credentials:           runner.credentials,
		aiHomeDir:             runner.aiHomeDir,
		upstreamOrigin:        origin,
		pool:                  pool,
		initial:               initial,
		defaultClient:         runner.httpClient,
		registry:              registry,
		remainingThresholdBPS: cfg.RemainingThresholdBPS,
		notice:                autoSwitchNoticeWriter(runner.stderr),
		logPath:               autoSwitchLogPathFor(runner.aiHomeDir, "agy-auto-switch.log"),
		now:                   time.Now,
		current:               initial,
		lastUsed:              map[string]int64{initial.ref.String(): time.Now().UnixMilli()},
		inMemory:              make(map[string]autoSwitchCooldown),
		invalidAccounts:       make(map[string]agyInvalidAccount),
		blockedModels:         make(map[string]runtimecore.FailureKind),
		projects:              make(map[string]agyCachedProject),
		egressClients:         make(map[string]*http.Client),
	}, nil
}

func agyAutoSwitchAccountFromSpec(spec providerlaunch.LaunchSpec) (agyAutoSwitchAccount, error) {
	auth, ok := spec.RevealCredential().(*agy.OAuthAuth)
	if !ok || auth == nil {
		return agyAutoSwitchAccount{}, errors.New("账号凭据不是有效的 agy OAuth")
	}
	token := strings.TrimSpace(auth.AccessToken())
	hasRefresh := strings.TrimSpace(auth.RefreshToken()) != ""
	if token == "" && !hasRefresh {
		return agyAutoSwitchAccount{}, errors.New("账号凭据没有可用的 access token 或 refresh token")
	}
	return agyAutoSwitchAccount{
		providerID:      agy.ProviderID,
		ref:             spec.AccountRef(),
		displayID:       spec.CLIAccountID().String(),
		email:           strings.TrimSpace(auth.Email()),
		token:           token,
		expiresAtMS:     auth.ExpiresAtMS(),
		hasRefreshToken: hasRefresh,
	}, nil
}

func (*agyAutoSwitchProxy) envVarName() string {
	return agyCloudCodeURLEnv
}

func (proxy *agyAutoSwitchProxy) startSwitchEvents(ctx context.Context, environment []string) func() {
	emit, stop := startAutoSwitchEventsWorker(ctx, proxy.aiHomeDir, agy.ProviderID, environment, proxy.appendLogLine)
	proxy.onSwitch = emit
	return stop
}

func (proxy *agyAutoSwitchProxy) close() {
	if proxy == nil {
		return
	}
	proxy.egressMu.Lock()
	transports := proxy.egressTransports
	proxy.egressTransports = nil
	proxy.egressClients = make(map[string]*http.Client)
	proxy.egressMu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

func (proxy *agyAutoSwitchProxy) ServeHTTP(writer http.ResponseWriter, incoming *http.Request) {
	if proxy == nil || incoming == nil {
		http.Error(writer, "invalid proxy request", http.StatusBadRequest)
		return
	}
	body, err := readReplayableBody(incoming)
	if err != nil {
		writeProxyError(writer, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	switch {
	case isAgyInferencePath(incoming.URL.Path):
		proxy.serveInference(incoming, body, writer)
	case isAgyControlPlanePath(incoming.URL.Path):
		proxy.serveControlPlane(incoming, body, writer)
	default:
		proxy.servePassthrough(incoming, body, writer)
	}
}

func (proxy *agyAutoSwitchProxy) serveInference(
	incoming *http.Request,
	body []byte,
	writer http.ResponseWriter,
) {
	ctx := incoming.Context()
	model := agyRequestModel(body)
	retriedRefreshed := make(map[accountcore.AccountRef]bool)
	triedTransient := make(map[accountcore.AccountRef]bool)
	var overrideAccount *agyAutoSwitchAccount
	forceProxyToken := false

	for attempt := 0; attempt < agyAutoSwitchMaxAttempt; attempt++ {
		if ctx.Err() != nil {
			return
		}
		var (
			account        agyAutoSwitchAccount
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
				writeProxyError(writer, selectedStatus, "no healthy agy accounts available")
				return
			}
		}

		if useProxyToken || !proxy.isInitialAccount(account) {
			refreshed, refreshErr := proxy.ensureFreshCredential(ctx, account)
			if refreshErr != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(refreshErr, accountcredentials.ErrReauthenticationRequired) {
					proxy.logf("agy #%s 需要重新认证，标记失效并换号", account.displayID)
					proxy.recordInvalidAccount(account, account.token, runtimecore.FailureReauthenticationRequired, proxy.now())
				} else {
					proxy.logf("agy #%s OAuth 刷新失败: %v", account.displayID, refreshErr)
					triedTransient[account.ref] = true
					proxy.recordCooldown(account, model, runtimecore.FailureUpstreamUnavailable, proxy.now().Add(runtimecore.GuessedCooldown))
				}
				if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, "凭据不可用自动换号", triedTransient); waitErr != nil {
					return
				} else if retry {
					continue
				}
				writeProxyError(writer, http.StatusServiceUnavailable, "no healthy agy accounts available")
				return
			}
			account = refreshed
			useProxyToken = true
		}

		client, egressErr := proxy.clientForAccount(ctx, account.ref)
		if egressErr != nil {
			if ctx.Err() != nil {
				return
			}
			proxy.logf("agy #%s 账号出口不可用（fail-closed）: %v", account.displayID, egressErr)
			triedTransient[account.ref] = true
			if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, "账号出口不可用自动换号", triedTransient); waitErr != nil {
				return
			} else if retry {
				continue
			}
			writeProxyError(writer, http.StatusBadGateway, "account egress unavailable")
			return
		}

		project := ""
		if useProxyToken || !proxy.isInitialAccount(account) {
			var projectErr error
			project, projectErr = proxy.ensureAccountProject(ctx, incoming, account, client)
			if projectErr != nil {
				if ctx.Err() != nil {
					return
				}
				var loadErr *agyProjectLoadError
				if errors.As(projectErr, &loadErr) {
					observedAt := proxy.now()
					decision, ok := classifyAgyHTTPFailure(loadErr.statusCode, loadErr.header, loadErr.body, observedAt)
					if ok && decision.refreshable && !retriedRefreshed[account.ref] {
						refreshed, changed, refreshErr := proxy.reloadOrForceRefreshAccount(ctx, account, account.token)
						if changed {
							retriedRefreshed[account.ref] = true
							overrideAccount = &refreshed
							forceProxyToken = true
							continue
						}
						if isTransientAgyRefreshError(refreshErr) {
							decision.kind = runtimecore.FailureUpstreamUnavailable
							decision.action = autoSwitchActionTransientCooldown
							decision.until = observedAt.Add(runtimecore.GuessedCooldown)
						}
					}
					if ok && proxy.applyInferenceFailure(ctx, writer, account, account.token, model, decision, loadErr.statusCode, loadErr.header, loadErr.body, observedAt, triedTransient) {
						continue
					}
					writeBufferedStatusResponse(writer, loadErr.statusCode, loadErr.header, loadErr.body)
					return
				}
				proxy.logf("agy #%s 获取 project 失败: %v", account.displayID, projectErr)
				triedTransient[account.ref] = true
				proxy.recordCooldown(account, model, runtimecore.FailureUpstreamUnavailable, proxy.now().Add(runtimecore.GuessedCooldown))
				if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, "项目解析失败自动换号", triedTransient); waitErr != nil {
					return
				} else if retry {
					continue
				}
				writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
				return
			}
		}

		sentToken := proxy.sentTokenForRequest(incoming, account, useProxyToken)
		response, err := proxy.forwardWithAccount(ctx, incoming, body, account, client, useProxyToken, project)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			proxy.logf("自动换号代理转发失败（agy #%s）: %v", account.displayID, err)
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
		decision, ok := classifyAgyHTTPFailure(response.StatusCode, response.Header, limitedBody, observedAt)
		if !ok {
			proxy.logf("无法分类 agy HTTP %d 响应，原样透传", response.StatusCode)
			writeBufferedStatusResponse(writer, response.StatusCode, response.Header, limitedBody)
			return
		}
		if decision.refreshable && !retriedRefreshed[account.ref] {
			refreshed, changed, refreshErr := proxy.reloadOrForceRefreshAccount(ctx, account, sentToken)
			if changed {
				retriedRefreshed[account.ref] = true
				overrideAccount = &refreshed
				forceProxyToken = true
				continue
			}
			if isTransientAgyRefreshError(refreshErr) {
				decision.kind = runtimecore.FailureUpstreamUnavailable
				decision.action = autoSwitchActionTransientCooldown
				decision.until = observedAt.Add(runtimecore.GuessedCooldown)
			}
		}
		if proxy.applyInferenceFailure(ctx, writer, account, sentToken, model, decision, response.StatusCode, response.Header, limitedBody, observedAt, triedTransient) {
			continue
		}
		return
	}
	writeProxyError(writer, http.StatusBadGateway, "exceeded auto-switch attempt limit")
}

func (proxy *agyAutoSwitchProxy) applyInferenceFailure(
	ctx context.Context,
	writer http.ResponseWriter,
	account agyAutoSwitchAccount,
	sentToken string,
	model string,
	decision agyFailureDecision,
	statusCode int,
	header http.Header,
	body []byte,
	observedAt time.Time,
	triedTransient map[accountcore.AccountRef]bool,
) bool {
	switch decision.action {
	case autoSwitchActionNone:
		writeBufferedStatusResponse(writer, statusCode, header, body)
		return false
	case autoSwitchActionInvalidateAccount:
		proxy.recordInvalidAccount(account, sentToken, decision.kind, observedAt)
		if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, fmt.Sprintf("账号失效自动换号（%s）", decision.kind), triedTransient); waitErr != nil {
			return false
		} else if retry {
			return true
		}
		writeBufferedStatusResponse(writer, statusCode, header, body)
		return false
	case autoSwitchActionBlockModel:
		proxy.recordBlockedModel(account, model, decision.kind, observedAt)
		if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, fmt.Sprintf("模型不可用自动换号（%s）", decision.kind), triedTransient); waitErr != nil {
			return false
		} else if retry {
			return true
		}
		writeBufferedStatusResponse(writer, statusCode, header, body)
		return false
	case autoSwitchActionRateLimit:
		proxy.recordCooldown(account, model, decision.kind, decision.until)
		if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, "429 自动换号", triedTransient); waitErr != nil {
			return false
		} else if retry {
			return true
		}
		writeBufferedStatusResponse(writer, statusCode, header, body)
		return false
	case autoSwitchActionTransientCooldown:
		triedTransient[account.ref] = true
		proxy.recordCooldown(account, model, decision.kind, decision.until)
		if retry, waitErr := proxy.switchOrWaitAfterFailure(ctx, account, model, fmt.Sprintf("上游异常自动换号（%s）", decision.kind), triedTransient); waitErr != nil {
			return false
		} else if retry {
			return true
		}
		writeBufferedStatusResponse(writer, statusCode, header, body)
		return false
	default:
		writeBufferedStatusResponse(writer, statusCode, header, body)
		return false
	}
}

func (proxy *agyAutoSwitchProxy) serveControlPlane(
	incoming *http.Request,
	body []byte,
	writer http.ResponseWriter,
) {
	ctx := incoming.Context()
	retriedRefreshed := make(map[accountcore.AccountRef]bool)
	tried := make(map[accountcore.AccountRef]bool)
	var overrideAccount *agyAutoSwitchAccount
	forceProxyToken := false
	isLoadCodeAssist := isAgyLoadCodeAssistPath(incoming.URL.Path)

	for attempt := 0; attempt < agyAutoSwitchMaxAttempt; attempt++ {
		if ctx.Err() != nil {
			return
		}
		var (
			account       agyAutoSwitchAccount
			useProxyToken = forceProxyToken
		)
		if overrideAccount != nil {
			account = *overrideAccount
			overrideAccount = nil
			forceProxyToken = false
		} else {
			forceProxyToken = false
			account = proxy.currentAccount()
			if account.ref == "" || proxy.accountBlockedInMemory(account.ref, "") || tried[account.ref] {
				next, switched, _ := proxy.nextAccount(ctx, account.ref, "", tried)
				if next.ref == "" {
					writeProxyError(writer, http.StatusServiceUnavailable, "no healthy agy accounts available")
					return
				}
				if switched && next.ref != account.ref {
					proxy.logf("控制面检测到当前账号失效，自动换号：agy #%s → agy #%s", account.displayID, next.displayID)
				}
				account = next
			}
		}

		if useProxyToken || !proxy.isInitialAccount(account) {
			refreshed, refreshErr := proxy.ensureFreshCredential(ctx, account)
			if refreshErr != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(refreshErr, accountcredentials.ErrReauthenticationRequired) {
					proxy.recordInvalidAccount(account, account.token, runtimecore.FailureReauthenticationRequired, proxy.now())
				} else {
					tried[account.ref] = true
				}
				if next, switched, _ := proxy.nextAccount(ctx, account.ref, "", tried); next.ref != "" && next.ref != account.ref {
					if switched {
						proxy.logf("控制面凭据不可用，自动换号：agy #%s → agy #%s", account.displayID, next.displayID)
					}
					continue
				}
				writeProxyError(writer, http.StatusServiceUnavailable, "no healthy agy accounts available")
				return
			}
			account = refreshed
			useProxyToken = true
		}

		client, egressErr := proxy.clientForAccount(ctx, account.ref)
		if egressErr != nil {
			if ctx.Err() != nil {
				return
			}
			tried[account.ref] = true
			if next, switched, _ := proxy.nextAccount(ctx, account.ref, "", tried); next.ref != "" && next.ref != account.ref {
				if switched {
					proxy.logf("控制面账号出口不可用，自动换号：agy #%s → agy #%s", account.displayID, next.displayID)
				}
				continue
			}
			writeProxyError(writer, http.StatusBadGateway, "account egress unavailable")
			return
		}

		project := ""
		if (useProxyToken || !proxy.isInitialAccount(account)) && !isLoadCodeAssist {
			var projectErr error
			project, projectErr = proxy.ensureAccountProject(ctx, incoming, account, client)
			if projectErr != nil {
				if ctx.Err() != nil {
					return
				}
				var loadErr *agyProjectLoadError
				if errors.As(projectErr, &loadErr) {
					observedAt := proxy.now()
					decision, ok := classifyAgyHTTPFailure(loadErr.statusCode, loadErr.header, loadErr.body, observedAt)
					if ok && decision.action == autoSwitchActionInvalidateAccount {
						transientRefresh := false
						if decision.refreshable && !retriedRefreshed[account.ref] {
							refreshed, changed, refreshErr := proxy.reloadOrForceRefreshAccount(ctx, account, account.token)
							if changed {
								retriedRefreshed[account.ref] = true
								overrideAccount = &refreshed
								forceProxyToken = true
								continue
							}
							transientRefresh = isTransientAgyRefreshError(refreshErr)
						}
						if !transientRefresh {
							proxy.recordInvalidAccount(account, account.token, decision.kind, observedAt)
						} else {
							tried[account.ref] = true
						}
						if next, switched, _ := proxy.nextAccount(ctx, account.ref, "", tried); next.ref != "" && next.ref != account.ref {
							if switched {
								proxy.logf("控制面账号失效（%s），自动换号：agy #%s → agy #%s", decision.kind, account.displayID, next.displayID)
							}
							continue
						}
					}
					writeBufferedStatusResponse(writer, loadErr.statusCode, loadErr.header, loadErr.body)
					return
				}
				writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
				return
			}
		}

		sentToken := proxy.sentTokenForRequest(incoming, account, useProxyToken)
		response, err := proxy.forwardWithAccount(ctx, incoming, body, account, client, useProxyToken, project)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
			return
		}
		if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
			writeForwardResponse(writer, response)
			return
		}
		limitedBody, readErr := io.ReadAll(io.LimitReader(response.Body, autoSwitchErrorBodyLimit))
		_ = response.Body.Close()
		if readErr != nil {
			limitedBody = nil
		}
		observedAt := proxy.now()
		decision, ok := classifyAgyHTTPFailure(response.StatusCode, response.Header, limitedBody, observedAt)
		if ok && decision.action == autoSwitchActionInvalidateAccount {
			transientRefresh := false
			if decision.refreshable && !retriedRefreshed[account.ref] {
				refreshed, changed, refreshErr := proxy.reloadOrForceRefreshAccount(ctx, account, sentToken)
				if changed {
					retriedRefreshed[account.ref] = true
					overrideAccount = &refreshed
					forceProxyToken = true
					continue
				}
				transientRefresh = isTransientAgyRefreshError(refreshErr)
			}
			if !transientRefresh {
				proxy.recordInvalidAccount(account, sentToken, decision.kind, observedAt)
			} else {
				tried[account.ref] = true
			}
			if next, switched, _ := proxy.nextAccount(ctx, account.ref, "", tried); next.ref != "" && next.ref != account.ref {
				if switched {
					proxy.logf("控制面账号失效（%s），自动换号：agy #%s → agy #%s", decision.kind, account.displayID, next.displayID)
				}
				continue
			}
		}
		writeBufferedStatusResponse(writer, response.StatusCode, response.Header, limitedBody)
		return
	}
	writeProxyError(writer, http.StatusBadGateway, "exceeded auto-switch attempt limit")
}

func isTransientAgyRefreshError(err error) bool {
	return err != nil &&
		!errors.Is(err, accountcredentials.ErrReauthenticationRequired) &&
		errors.Is(err, accountcredentials.ErrRefreshUnavailable)
}

func (proxy *agyAutoSwitchProxy) servePassthrough(
	incoming *http.Request,
	body []byte,
	writer http.ResponseWriter,
) {
	ctx := incoming.Context()
	account := proxy.currentAccount()
	if account.ref != "" && proxy.accountBlockedInMemory(account.ref, "") {
		if next, _, _ := proxy.nextAccount(ctx, account.ref, "", nil); next.ref != "" {
			account = next
		}
	}
	useProxyToken := !proxy.isInitialAccount(account)
	if useProxyToken {
		refreshed, err := proxy.ensureFreshCredential(ctx, account)
		if err != nil || strings.TrimSpace(refreshed.token) == "" {
			writeProxyError(writer, http.StatusServiceUnavailable, "no healthy agy accounts available")
			return
		}
		account = refreshed
	}
	client, err := proxy.clientForAccount(ctx, account.ref)
	if err != nil {
		writeProxyError(writer, http.StatusBadGateway, "account egress unavailable")
		return
	}
	project := ""
	if useProxyToken {
		resolved, projErr := proxy.ensureAccountProject(ctx, incoming, account, client)
		if projErr != nil {
			writeProxyError(writer, http.StatusBadGateway, "account project unavailable")
			return
		}
		project = resolved
	}
	response, forwardErr := proxy.forwardWithAccount(ctx, incoming, body, account, client, useProxyToken, project)
	if forwardErr != nil {
		writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
		return
	}
	writeForwardResponse(writer, response)
}

func (proxy *agyAutoSwitchProxy) forwardWithAccount(
	ctx context.Context,
	incoming *http.Request,
	body []byte,
	account agyAutoSwitchAccount,
	client *http.Client,
	forceProxyToken bool,
	project string,
) (*http.Response, error) {
	keepIncomingIdentity := !forceProxyToken && proxy.isInitialAccount(account) &&
		strings.TrimSpace(incoming.Header.Get("Authorization")) != ""
	outBody := body
	if !keepIncomingIdentity && project != "" {
		outBody = rewriteAgyRequestProject(body, project)
	}
	request, err := newForwardRequest(ctx, incoming, proxy.upstreamOrigin, outBody)
	if err != nil {
		return nil, err
	}
	// Let http.Transport decompress gzip transparently so 429/401/403 JSON envelopes are readable.
	request.Header.Del("Accept-Encoding")
	if len(outBody) != len(body) {
		request.Header.Set("Content-Length", strconv.Itoa(len(outBody)))
		request.ContentLength = int64(len(outBody))
	}
	if !keepIncomingIdentity {
		request.Header.Set("Authorization", "Bearer "+account.token)
	}
	return trackUpstreamRequest(&proxy.manualCore.inflight, ctx, account.ref.String(), func(c context.Context) (*http.Response, error) {
		return client.Do(request.WithContext(c))
	})
}

func (proxy *agyAutoSwitchProxy) sentTokenForRequest(
	incoming *http.Request,
	account agyAutoSwitchAccount,
	forceProxyToken bool,
) string {
	if !forceProxyToken && proxy.isInitialAccount(account) {
		if headerToken := extractBearerToken(incoming.Header.Get("Authorization")); headerToken != "" {
			return headerToken
		}
	}
	return strings.TrimSpace(account.token)
}

func (proxy *agyAutoSwitchProxy) tokenNeedsRefresh(account agyAutoSwitchAccount) bool {
	if strings.TrimSpace(account.token) == "" {
		return true
	}
	if account.expiresAtMS <= 0 {
		return false
	}
	return proxy.now().Add(agyProactiveRefreshLead).UnixMilli() >= account.expiresAtMS
}

func (proxy *agyAutoSwitchProxy) ensureFreshCredential(
	ctx context.Context,
	account agyAutoSwitchAccount,
) (agyAutoSwitchAccount, error) {
	if !proxy.tokenNeedsRefresh(account) {
		return account, nil
	}
	if reloaded, ok := proxy.reloadAccountFromStore(ctx, account); ok && !proxy.tokenNeedsRefresh(reloaded) {
		proxy.updateCurrentAccount(reloaded, true)
		return reloaded, nil
	}
	if proxy.credentials == nil || !account.hasRefreshToken {
		if strings.TrimSpace(account.token) != "" {
			return account, nil
		}
		return agyAutoSwitchAccount{}, accountcredentials.ErrRefreshUnavailable
	}
	proxy.refreshMu.Lock()
	defer proxy.refreshMu.Unlock()
	if reloaded, ok := proxy.reloadAccountFromStore(ctx, account); ok && !proxy.tokenNeedsRefresh(reloaded) {
		proxy.updateCurrentAccount(reloaded, true)
		return reloaded, nil
	}
	var (
		binding accountapp.CredentialBinding
		err     error
	)
	if resolver, ok := proxy.credentials.(agyCredentialBindingResolver); ok {
		binding, err = resolver.ResolveCredentialBinding(ctx, account.ref)
	} else {
		binding, err = proxy.credentials.ForceRefreshCredentialBinding(ctx, account.ref)
	}
	if err != nil {
		return agyAutoSwitchAccount{}, err
	}
	updated, err := applyAgyBindingToAccount(account, binding)
	if err != nil {
		return agyAutoSwitchAccount{}, err
	}
	proxy.updateCurrentAccount(updated, true)
	return updated, nil
}

func (proxy *agyAutoSwitchProxy) reloadOrForceRefreshAccount(
	ctx context.Context,
	account agyAutoSwitchAccount,
	sentToken string,
) (agyAutoSwitchAccount, bool, error) {
	trimmedSent := strings.TrimSpace(sentToken)
	if reloaded, ok := proxy.reloadAccountFromStore(ctx, account); ok &&
		reloaded.token != "" && reloaded.token != trimmedSent {
		proxy.updateCurrentAccount(reloaded, true)
		return reloaded, true, nil
	}
	if proxy.credentials == nil || !account.hasRefreshToken {
		return agyAutoSwitchAccount{}, false, accountcredentials.ErrRefreshUnavailable
	}
	proxy.refreshMu.Lock()
	defer proxy.refreshMu.Unlock()
	if reloaded, ok := proxy.reloadAccountFromStore(ctx, account); ok &&
		reloaded.token != "" && reloaded.token != trimmedSent {
		proxy.updateCurrentAccount(reloaded, true)
		return reloaded, true, nil
	}
	binding, err := proxy.credentials.ForceRefreshCredentialBinding(ctx, account.ref)
	if err != nil {
		return agyAutoSwitchAccount{}, false, err
	}
	updated, err := applyAgyBindingToAccount(account, binding)
	if err != nil || updated.token == "" || updated.token == trimmedSent {
		return agyAutoSwitchAccount{}, false, err
	}
	proxy.updateCurrentAccount(updated, true)
	proxy.mu.Lock()
	delete(proxy.projects, updated.ref.String())
	proxy.mu.Unlock()
	return updated, true, nil
}

func (proxy *agyAutoSwitchProxy) reloadAccountFromStore(
	ctx context.Context,
	account agyAutoSwitchAccount,
) (agyAutoSwitchAccount, bool) {
	if proxy.store == nil || account.ref == "" {
		return agyAutoSwitchAccount{}, false
	}
	binding, err := proxy.store.GetCredentialBinding(ctx, account.ref)
	if err != nil {
		return agyAutoSwitchAccount{}, false
	}
	updated, err := applyAgyBindingToAccount(account, binding)
	if err != nil {
		return agyAutoSwitchAccount{}, false
	}
	return updated, true
}

func applyAgyBindingToAccount(
	account agyAutoSwitchAccount,
	binding accountapp.CredentialBinding,
) (agyAutoSwitchAccount, error) {
	if !binding.IsValid() || binding.AccountRef() != account.ref {
		return agyAutoSwitchAccount{}, errors.New("凭据绑定与账号不匹配")
	}
	auth, ok := binding.Credential().(*agy.OAuthAuth)
	if !ok || auth == nil {
		return agyAutoSwitchAccount{}, errors.New("账号凭据不是有效的 agy OAuth")
	}
	updated := account
	updated.token = strings.TrimSpace(auth.AccessToken())
	updated.expiresAtMS = auth.ExpiresAtMS()
	updated.hasRefreshToken = strings.TrimSpace(auth.RefreshToken()) != ""
	if email := strings.TrimSpace(auth.Email()); email != "" {
		updated.email = email
	}
	return updated, nil
}

func (proxy *agyAutoSwitchProxy) ensureAccountProject(
	ctx context.Context,
	incoming *http.Request,
	account agyAutoSwitchAccount,
	client *http.Client,
) (string, error) {
	now := proxy.now()
	key := account.ref.String()
	proxy.mu.RLock()
	cached, found := proxy.projects[key]
	proxy.mu.RUnlock()
	if found && cached.expiresAt.After(now) {
		return cached.project, nil
	}
	payload, err := json.Marshal(map[string]any{
		"metadata": map[string]string{
			"ideType":    "ANTIGRAVITY",
			"platform":   "PLATFORM_UNSPECIFIED",
			"pluginType": "GEMINI",
		},
	})
	if err != nil {
		return "", err
	}
	target := *proxy.upstreamOrigin
	target.Path = joinURLPath(target.Path, "/v1internal:loadCodeAssist")
	target.RawQuery = ""
	loadCtx, cancel := context.WithTimeout(ctx, agyLoadProjectTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(loadCtx, http.MethodPost, target.String(), bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+account.token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if ua := strings.TrimSpace(incoming.Header.Get("User-Agent")); ua != "" {
		request.Header.Set("User-Agent", ua)
	} else if ua := codeassist.UserAgent(); ua != "" {
		request.Header.Set("User-Agent", ua)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		errBody, _ := io.ReadAll(io.LimitReader(response.Body, autoSwitchErrorBodyLimit))
		return "", &agyProjectLoadError{
			statusCode: response.StatusCode,
			header:     response.Header.Clone(),
			body:       errBody,
		}
	}
	var doc struct {
		Project string `json:"cloudaicompanionProject"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, agyMaxProjectBytes)).Decode(&doc); err != nil {
		return "", err
	}
	project := strings.TrimSpace(doc.Project)
	ttl := agyProjectCacheTTL
	if project == "" {
		ttl = agyEmptyProjectCacheTTL
	}
	proxy.mu.Lock()
	if proxy.projects == nil {
		proxy.projects = make(map[string]agyCachedProject)
	}
	proxy.projects[key] = agyCachedProject{project: project, expiresAt: now.Add(ttl)}
	proxy.mu.Unlock()
	return project, nil
}

func (proxy *agyAutoSwitchProxy) clientForAccount(
	ctx context.Context,
	accountRef accountcore.AccountRef,
) (*http.Client, error) {
	egress, err := runtimeegress.ResolveAccountLaunchEgress(ctx, proxy.aiHomeDir, agy.ProviderID, accountRef.String())
	if err != nil {
		return nil, err
	}
	if !egress.Bound {
		return proxy.defaultClient, nil
	}
	var (
		cacheKey string
		proxyFn  func(*http.Request) (*url.URL, error)
	)
	if egress.Mode == "direct" || egress.Mode == "tun" {
		cacheKey = "direct"
		proxyFn = nil
	} else {
		rawProxy := strings.TrimSpace(egress.ProxyURL)
		if rawProxy == "" {
			return nil, errors.New("账号出口缺少代理地址")
		}
		parsed, parseErr := url.Parse(rawProxy)
		if parseErr != nil || parsed.Scheme == "" || parsed.Host == "" {
			return nil, errors.New("账号出口代理地址无效")
		}
		if strings.EqualFold(parsed.Scheme, "socks5h") {
			cp := *parsed
			cp.Scheme = "socks5"
			parsed = &cp
		}
		cacheKey = parsed.String()
		proxyFn = http.ProxyURL(parsed)
	}
	proxy.egressMu.Lock()
	defer proxy.egressMu.Unlock()
	if client, found := proxy.egressClients[cacheKey]; found {
		return client, nil
	}
	// No global http.Client.Timeout so streaming SSE responses are never cut off mid-turn.
	transport := &http.Transport{
		Proxy:                 proxyFn,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	client := &http.Client{Transport: transport}
	proxy.egressClients[cacheKey] = client
	proxy.egressTransports = append(proxy.egressTransports, transport)
	return client, nil
}

func (proxy *agyAutoSwitchProxy) switchOrWaitAfterFailure(
	ctx context.Context,
	failedAccount agyAutoSwitchAccount,
	model string,
	reason string,
	triedTransient map[accountcore.AccountRef]bool,
) (bool, error) {
	next, switched, earliest := proxy.nextAccount(ctx, failedAccount.ref, model, triedTransient)
	if switched && next.ref != failedAccount.ref {
		proxy.logf(
			"%s：agy #%s → agy #%s（模型 %s）",
			reason,
			failedAccount.displayID,
			next.displayID,
			autoSwitchModelLabel(model),
		)
		return true, nil
	}
	if next.ref != "" && next.ref != failedAccount.ref {
		return true, nil
	}
	if !earliest.IsZero() {
		if cur := proxy.currentAccount(); cur.ref != "" && proxy.manualCore.hasBypass(cur.ref.String(), proxy.now()) {
			return true, nil
		}
		wait := earliest.Sub(proxy.now())
		if wait > agyAutoSwitchMaxWait {
			proxy.logf(
				"agy 账号均在长时间限流冷却中（最早 %s，超过 %s 等待上限），直接透传错误",
				earliest.Local().Format("01-02 15:04:05"),
				agyAutoSwitchMaxWait,
			)
			return false, nil
		}
		proxy.logf(
			"agy 账号均在短暂限流冷却中，等待至 %s 后重试",
			earliest.Local().Format("01-02 15:04:05"),
		)
		if err := proxy.waitUntil(ctx, earliest); err != nil {
			if errors.Is(err, errAutoSwitchManualWake) {
				return true, nil
			}
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (proxy *agyAutoSwitchProxy) currentAccount() agyAutoSwitchAccount {
	proxy.mu.RLock()
	defer proxy.mu.RUnlock()
	return proxy.current
}

func (proxy *agyAutoSwitchProxy) nextAccount(
	ctx context.Context,
	failedRef accountcore.AccountRef,
	model string,
	excluded map[accountcore.AccountRef]bool,
) (agyAutoSwitchAccount, bool, time.Time) {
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
		proxy.logf("读取 agy 自动换号候选失败: %v", err)
		return agyAutoSwitchAccount{}, false, time.Time{}
	}
	if len(usable) == 0 {
		return agyAutoSwitchAccount{}, false, earliest
	}
	sortAgyCandidates(usable, now)
	chosen := usable[0]
	proxy.mu.Lock()
	previous := proxy.current
	proxy.current = chosen
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[chosen.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	proxy.manualCore.clearBypass()
	proxy.announceAccountSwitch(previous, chosen, model)
	return chosen, true, time.Time{}
}

func sortAgyCandidates(candidates []agyAutoSwitchAccount, now time.Time) {
	sort.SliceStable(candidates, func(left, right int) bool {
		a, b := candidates[left], candidates[right]
		aWeight := agyAdjustedWeight(a, now)
		bWeight := agyAdjustedWeight(b, now)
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
}

// providerIDs 返回 agy 账号池的 Provider 过滤集合，供账号投影查询收窄范围。
func (proxy *agyAutoSwitchProxy) providerIDs() []string {
	ids := make([]string, 0, len(proxy.pool))
	for providerID := range proxy.pool {
		ids = append(ids, providerID)
	}
	sort.Strings(ids)
	return ids
}

func (proxy *agyAutoSwitchProxy) loadCandidateContext(
	ctx context.Context,
) (map[string]runtimecore.AccountState, map[string][]runtimecore.AccountBlock, error) {
	states, err := proxy.store.ListAccountStates(ctx)
	if err != nil {
		return nil, nil, err
	}
	blocks, err := proxy.store.ListAccountBlocks(ctx)
	if err != nil {
		return nil, nil, err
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
	return stateByRef, blocksByRef, nil
}

func (proxy *agyAutoSwitchProxy) loadCandidates(
	ctx context.Context,
	model string,
	now time.Time,
	excluded map[accountcore.AccountRef]bool,
) ([]agyAutoSwitchAccount, time.Time, error) {
	stateByRef, blocksByRef, err := proxy.loadCandidateContext(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	usable := make([]agyAutoSwitchAccount, 0, 8)
	var earliest time.Time
	after := accountcore.AccountRef("")
	for {
		query, queryErr := accountapp.NewProviderOverviewQuery(after, autoSwitchOverviewLimit, proxy.providerIDs())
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
			if candidate, cooldown, waitable, ok := proxy.evaluateOverview(ctx, row, stateByRef, blocksByRef, model, now); ok {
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

func (proxy *agyAutoSwitchProxy) evaluateOverview(
	ctx context.Context,
	row accountapp.AccountOverview,
	stateByRef map[string]runtimecore.AccountState,
	blocksByRef map[string][]runtimecore.AccountBlock,
	model string,
	now time.Time,
) (agyAutoSwitchAccount, time.Time, bool, bool) {
	candidate, cooldown, waitable, ok := proxy.evaluateStoreOverview(ctx, row, stateByRef, blocksByRef, model, now)
	if !ok {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	cooldownKey := autoSwitchCooldownKey(candidate.ref, model)
	proxy.mu.RLock()
	inMemCooldown := proxy.inMemory[cooldownKey]
	invalidEntry, hasInvalidEntry := proxy.invalidAccounts[candidate.ref.String()]
	modelBlocked := false
	if strings.TrimSpace(model) != "" {
		_, modelBlocked = proxy.blockedModels[cooldownKey]
	}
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
		if proxy.shouldClearInvalidAccount(invalidEntry, row, candidate.token, candidate.expiresAtMS) {
			proxy.clearInvalidAccountIfMatches(candidate.ref, invalidEntry)
		} else {
			return agyAutoSwitchAccount{}, time.Time{}, false, false
		}
	}
	if modelBlocked {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	return candidate, cooldown, waitable, true
}

func (proxy *agyAutoSwitchProxy) evaluateStoreOverview(
	ctx context.Context,
	row accountapp.AccountOverview,
	stateByRef map[string]runtimecore.AccountState,
	blocksByRef map[string][]runtimecore.AccountBlock,
	model string,
	now time.Time,
) (agyAutoSwitchAccount, time.Time, bool, bool) {
	account := row.Account()
	providerID := strings.ToLower(strings.TrimSpace(account.ProviderID()))
	if !proxy.pool[providerID] || !account.Enabled() || !row.HasCredential() {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	if !strings.EqualFold(strings.TrimSpace(row.AuthKind()), "oauth") {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	if !proxy.accountSupportsModel(ctx, account.Ref(), model) {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	binding, err := proxy.store.GetCredentialBinding(ctx, account.Ref())
	if err != nil || !binding.IsValid() ||
		binding.ProviderID() != providerID || binding.AccountRef() != account.Ref() {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	auth, ok := binding.Credential().(*agy.OAuthAuth)
	if !ok || auth == nil {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	token := strings.TrimSpace(auth.AccessToken())
	hasRefresh := strings.TrimSpace(auth.RefreshToken()) != ""
	if token == "" && !hasRefresh {
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	weight, remainingBPS, hasRemaining, quotaCooldown, quotaWaitable, quotaPermanent := agyAccountModelQuota(row, model, now)
	candidate := agyAutoSwitchAccount{
		providerID:      providerID,
		ref:             account.Ref(),
		displayID:       account.CLIAccountID().String(),
		email:           strings.TrimSpace(auth.Email()),
		token:           token,
		expiresAtMS:     auth.ExpiresAtMS(),
		hasRefreshToken: hasRefresh,
		weight:          weight,
		remainingBPS:    remainingBPS,
		hasRemaining:    hasRemaining,
		active:          accountadmission.Active(proxy.aiHomeDir, providerID, account.Ref().String()),
	}
	proxy.mu.RLock()
	candidate.lastUsed = proxy.lastUsed[account.Ref().String()]
	proxy.mu.RUnlock()

	var cooldown time.Time
	waitable := false
	permanent := quotaPermanent
	addCooldown := func(until time.Time, allowWait bool) {
		if until.After(cooldown) {
			cooldown = until
		}
		if allowWait && until.After(now) {
			waitable = true
		}
	}
	if quotaCooldown.After(now) {
		addCooldown(quotaCooldown, quotaWaitable)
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
		return agyAutoSwitchAccount{}, time.Time{}, false, false
	}
	return candidate, cooldown, waitable, true
}

func (proxy *agyAutoSwitchProxy) recordCooldown(
	account agyAutoSwitchAccount,
	model string,
	kind runtimecore.FailureKind,
	until time.Time,
) {
	now := proxy.now()
	if !until.After(now) {
		until = now.Add(runtimecore.GuessedCooldown)
	}
	persistWait := autoSwitchPersistWait(now, until)
	if proxy.registry != nil && strings.TrimSpace(model) != "" {
		if route, err := runtimecore.NewModelRoute(account.ref, model); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			transition, recordErr := proxy.registry.RecordFailure(ctx, route, kind, persistWait)
			cancel()
			if recordErr != nil {
				proxy.logf(
					"记录账号模型冷却失败：%s #%s（模型 %s）: %v",
					account.providerID,
					account.displayID,
					autoSwitchModelLabel(model),
					recordErr,
				)
			} else if transition.CoolingDown() && transition.CooldownUntil().After(until) {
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

func (proxy *agyAutoSwitchProxy) recordSuccess(account agyAutoSwitchAccount, model string) {
	now := proxy.now()
	proxy.mu.Lock()
	delete(proxy.invalidAccounts, account.ref.String())
	if strings.TrimSpace(model) != "" {
		delete(proxy.blockedModels, autoSwitchCooldownKey(account.ref, model))
	}
	delete(proxy.inMemory, autoSwitchCooldownKey(account.ref, model))
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[account.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	if proxy.registry == nil || strings.TrimSpace(model) == "" {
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

func (proxy *agyAutoSwitchProxy) waitUntil(ctx context.Context, until time.Time) error {
	proxy.manualCore.waiterEnter()
	defer proxy.manualCore.waiterExit()
	wait := until.Sub(proxy.now())
	if wait < time.Second {
		wait = time.Second
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-proxy.manualCore.wakeChannel():
		return errAutoSwitchManualWake
	case <-timer.C:
		return nil
	}
}

func (proxy *agyAutoSwitchProxy) isInitialAccount(account agyAutoSwitchAccount) bool {
	return account.ref == proxy.initial.ref &&
		strings.EqualFold(account.providerID, proxy.initial.providerID)
}

// Called under switchMu after changing current.
func (proxy *agyAutoSwitchProxy) announceAccountSwitch(from, to agyAutoSwitchAccount, model string) {
	if proxy.onSwitch == nil || (from.ref == to.ref && from.providerID == to.providerID) {
		return
	}
	proxy.switchSequence++
	identity := func(account agyAutoSwitchAccount) sessionevents.AccountIdentity {
		return sessionevents.AccountIdentity{
			Provider:   account.providerID,
			AccountRef: account.ref.String(),
			AccountID:  account.displayID,
		}
	}
	proxy.onSwitch(sessionevents.AccountSwitch{
		EventID: fmt.Sprintf("%d:%d", proxy.now().UnixNano(), proxy.switchSequence),
		From:    identity(from),
		To:      identity(to),
		Model:   model,
		At:      proxy.now().UnixMilli(),
	})
}

func (proxy *agyAutoSwitchProxy) logf(format string, args ...any) {
	if proxy == nil {
		return
	}
	message := fmt.Sprintf(format, args...)
	if proxy.notice != nil {
		_, _ = fmt.Fprintf(proxy.notice, "[aih] %s\n", message)
	}
	proxy.appendLogLine(message)
}

func (proxy *agyAutoSwitchProxy) appendLogLine(message string) {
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

func writeBufferedStatusResponse(
	writer http.ResponseWriter,
	statusCode int,
	header http.Header,
	body []byte,
) {
	cloned := make(http.Header, len(header)+1)
	copyHeaders(cloned, header)
	removeHopByHopHeaders(cloned)
	cloned.Del("Content-Encoding")
	copyHeaders(writer.Header(), cloned)
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	writer.WriteHeader(statusCode)
	if len(body) > 0 {
		_, _ = writer.Write(body)
	}
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
	}
}

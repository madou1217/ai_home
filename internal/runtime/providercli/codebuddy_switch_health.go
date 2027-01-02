package providercli

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/transport/http/codebuddyfamilyrelay"
)

type autoSwitchInvalidAccount struct {
	kind       runtimecore.FailureKind
	token      string
	observedAt time.Time
}

type autoSwitchFailureAction uint8

const (
	autoSwitchActionNone autoSwitchFailureAction = iota
	autoSwitchActionInvalidateAccount
	autoSwitchActionBlockModel
	autoSwitchActionRateLimit
	autoSwitchActionTransientCooldown
)

func (proxy *codebuddyAutoSwitchProxy) accountUnavailable(
	ctx context.Context,
	ref accountcore.AccountRef,
	model string,
	now time.Time,
) bool {
	if proxy.accountBlockedInMemory(ref, model) {
		return true
	}
	proxy.mu.RLock()
	cooldownEntry := proxy.inMemory[autoSwitchCooldownKey(ref, model)]
	proxy.mu.RUnlock()
	if cooldownEntry.until.After(now) {
		return true
	}
	if proxy.registry != nil && strings.TrimSpace(model) != "" {
		if route, err := runtimecore.NewModelRoute(ref, model); err == nil {
			if eligibility, eligErr := proxy.registry.CheckEligibility(ctx, route); eligErr == nil &&
				eligibility.Status() != runtimecore.EligibilityAvailable {
				return true
			}
		}
	}
	return false
}

func (proxy *codebuddyAutoSwitchProxy) accountBlockedInMemory(
	ref accountcore.AccountRef,
	model string,
) bool {
	proxy.mu.RLock()
	defer proxy.mu.RUnlock()
	if _, invalid := proxy.invalidAccounts[ref.String()]; invalid {
		return true
	}
	if _, blocked := proxy.blockedModels[autoSwitchCooldownKey(ref, model)]; blocked {
		return true
	}
	return false
}

// prepareAttemptAccount 在发起上游请求前校验当前账号在账号库与内存中的可用性，
// 并在必要时提前切换到下一个优先级最高的健康账号，同时同步非启动账号的新鲜 token。
func (proxy *codebuddyAutoSwitchProxy) prepareAttemptAccount(
	ctx context.Context,
	model string,
	triedTransient map[accountcore.AccountRef]bool,
) (autoSwitchAccount, int) {
	now := proxy.now()
	account := proxy.currentAccount()
	if account.ref == "" {
		return account, 0
	}
	if proxy.manualCore.hasBypass(account.ref.String(), now) {
		return account, 0
	}

	// 先查库状态，以便凭据更新或新额度快照到达时能先解除已失效的内存标记。
	storeFound, storeCooldown, storeUsable, refreshed, storeErr := proxy.inspectAccountInStore(ctx, account, model, now)
	memBlocked := proxy.accountBlockedInMemory(account.ref, model)
	memCooldown := proxy.accountUnavailable(ctx, account.ref, model, now)

	storeUnavailable := storeErr == nil && storeFound && (!storeUsable || storeCooldown.After(now))
	if storeErr == nil && storeFound && storeUsable && !storeCooldown.After(now) &&
		!proxy.isInitialAccount(account) &&
		(refreshed.token != account.token || refreshed.uid != account.uid || refreshed.domain != account.domain) {
		proxy.updateCurrentCredential(refreshed)
		account = refreshed
	}

	if !memCooldown && !storeUnavailable && !triedTransient[account.ref] {
		return account, 0
	}

	next, switched, earliest := proxy.nextAccount(ctx, account.ref, model, triedTransient)
	if switched && next.ref != account.ref {
		reason := "当前账号已不可用"
		if memBlocked {
			reason = "当前账号已失效"
		} else if storeUnavailable && !storeUsable {
			reason = "账号库状态已失效或停用"
		}
		proxy.logf(
			"%s，自动换号：%s #%s → %s #%s（模型 %s）",
			reason,
			account.providerID,
			account.displayID,
			next.providerID,
			next.displayID,
			autoSwitchModelLabel(model),
		)
		return next, 0
	}
	if next.ref != "" && next.ref != account.ref {
		return next, 0
	}
	if !earliest.IsZero() {
		proxy.logf(
			"CodeBuddy 家族账号均在限流冷却中，等待至 %s 后重试",
			earliest.Local().Format("01-02 15:04:05"),
		)
		if waitErr := proxy.waitUntil(ctx, earliest); waitErr != nil {
			if errors.Is(waitErr, errAutoSwitchManualWake) {
				if cur := proxy.currentAccount(); cur.ref != "" {
					return cur, 0
				}
			}
			return autoSwitchAccount{}, 0
		}
		if afterWait, waitSwitched, _ := proxy.nextAccount(ctx, account.ref, model, triedTransient); afterWait.ref != "" {
			if waitSwitched && afterWait.ref != account.ref {
				proxy.logf(
					"等待结束自动换号：%s #%s → %s #%s（模型 %s）",
					account.providerID,
					account.displayID,
					afterWait.providerID,
					afterWait.displayID,
					autoSwitchModelLabel(model),
				)
			}
			return afterWait, 0
		}
		return autoSwitchAccount{}, http.StatusTooManyRequests
	}
	if storeFound && !storeUsable {
		return autoSwitchAccount{}, http.StatusServiceUnavailable
	}
	if triedTransient[account.ref] {
		return autoSwitchAccount{}, http.StatusBadGateway
	}
	return account, 0
}

func (proxy *codebuddyAutoSwitchProxy) updateCurrentCredential(updated autoSwitchAccount) {
	proxy.switchMu.Lock()
	defer proxy.switchMu.Unlock()
	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	if proxy.current.ref == updated.ref && proxy.current.providerID == updated.providerID {
		proxy.current.token = updated.token
		proxy.current.uid = updated.uid
		proxy.current.domain = updated.domain
		proxy.current.weight = updated.weight
		proxy.current.active = updated.active
	}
}

func (proxy *codebuddyAutoSwitchProxy) reloadAccountCredentialIfChanged(
	ctx context.Context,
	account autoSwitchAccount,
	sentToken string,
) (autoSwitchAccount, bool) {
	if proxy.store == nil || account.ref == "" {
		return autoSwitchAccount{}, false
	}
	binding, err := proxy.store.GetCredentialBinding(ctx, account.ref)
	if err != nil || !binding.IsValid() ||
		binding.ProviderID() != account.providerID || binding.AccountRef() != account.ref {
		return autoSwitchAccount{}, false
	}
	native, ok := binding.Credential().(*accountcore.NativeCredential)
	if !ok || !strings.EqualFold(native.AuthKind(), "oauth") {
		return autoSwitchAccount{}, false
	}
	token, err := codebuddyfamilyrelay.AccessTokenFromCredential(binding.Credential())
	token = strings.TrimSpace(token)
	if err != nil || token == "" || token == strings.TrimSpace(sentToken) {
		return autoSwitchAccount{}, false
	}
	domain := strings.TrimSpace(codebuddyfamilyrelay.DomainFromCredential(binding.Credential()))
	if domain == "" {
		domain = account.domain
	}
	updated := account
	updated.token = token
	updated.uid = codebuddyfamilyrelay.UserIDFromCredential(binding.Credential())
	updated.domain = domain
	if !proxy.isInitialAccount(updated) {
		proxy.updateCurrentCredential(updated)
	}
	return updated, true
}

func (proxy *codebuddyAutoSwitchProxy) inspectAccountInStore(
	ctx context.Context,
	account autoSwitchAccount,
	model string,
	now time.Time,
) (found bool, cooldown time.Time, usable bool, refreshed autoSwitchAccount, err error) {
	if proxy.store == nil || account.ref == "" {
		return false, time.Time{}, true, account, nil
	}
	pool, stateByRef, blocksByRef, err := proxy.loadCandidateContext(ctx)
	if err != nil {
		return false, time.Time{}, true, account, err
	}
	after := accountcore.AccountRef("")
	for {
		query, queryErr := accountapp.NewProviderOverviewQuery(after, autoSwitchOverviewLimit, proxy.providerIDs())
		if queryErr != nil {
			return false, time.Time{}, true, account, queryErr
		}
		rows, listErr := proxy.store.ListAccountOverviews(ctx, query)
		if listErr != nil {
			return false, time.Time{}, true, account, listErr
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			if row.Account().Ref() != account.ref {
				continue
			}
			candidate, rowCooldown, _, ok := proxy.evaluateStoreOverview(ctx, row, pool, stateByRef, blocksByRef, model, now)
			proxy.mu.RLock()
			invalidEntry, hasInvalidEntry := proxy.invalidAccounts[account.ref.String()]
			proxy.mu.RUnlock()
			if ok && hasInvalidEntry && proxy.shouldClearInvalidAccount(invalidEntry, row, candidate.token) {
				proxy.clearInvalidAccountIfMatches(account.ref, invalidEntry)
			}
			return true, rowCooldown, ok, candidate, nil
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
	if _, bindErr := proxy.store.GetCredentialBinding(ctx, account.ref); errors.Is(bindErr, accountapp.ErrAccountNotFound) {
		return true, time.Time{}, false, autoSwitchAccount{}, nil
	}
	return false, time.Time{}, true, account, nil
}

func (proxy *codebuddyAutoSwitchProxy) shouldClearInvalidAccount(
	entry autoSwitchInvalidAccount,
	row accountapp.AccountOverview,
	currentToken string,
) bool {
	if isAutoSwitchCredentialFailure(entry.kind) {
		trimmedToken := strings.TrimSpace(currentToken)
		return entry.token != "" && trimmedToken != "" && trimmedToken != entry.token
	}
	if entry.kind == runtimecore.FailureQuotaExhausted {
		quota, found := row.QuotaState()
		return found &&
			quota.CapturedAt().After(entry.observedAt) &&
			!strings.EqualFold(quota.Status(), "exhausted") &&
			(!quota.HasNumericRemaining() || quota.RemainingBPS() > 0)
	}
	return false
}

func (proxy *codebuddyAutoSwitchProxy) clearInvalidAccountIfMatches(
	ref accountcore.AccountRef,
	expected autoSwitchInvalidAccount,
) {
	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	if current, found := proxy.invalidAccounts[ref.String()]; found && current == expected {
		delete(proxy.invalidAccounts, ref.String())
	}
}

func (proxy *codebuddyAutoSwitchProxy) recordInvalidAccount(
	account autoSwitchAccount,
	sentToken string,
	kind runtimecore.FailureKind,
	observedAt time.Time,
) {
	token := strings.TrimSpace(sentToken)
	if token == "" {
		token = strings.TrimSpace(account.token)
	}
	proxy.mu.Lock()
	if proxy.invalidAccounts == nil {
		proxy.invalidAccounts = make(map[string]autoSwitchInvalidAccount)
	}
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.invalidAccounts[account.ref.String()] = autoSwitchInvalidAccount{
		kind:       kind,
		token:      token,
		observedAt: observedAt,
	}
	proxy.lastUsed[account.ref.String()] = observedAt.UnixMilli()
	proxy.mu.Unlock()
}

func (proxy *codebuddyAutoSwitchProxy) recordBlockedModel(
	account autoSwitchAccount,
	model string,
	kind runtimecore.FailureKind,
	observedAt time.Time,
) {
	proxy.mu.Lock()
	if proxy.blockedModels == nil {
		proxy.blockedModels = make(map[string]runtimecore.FailureKind)
	}
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.blockedModels[autoSwitchCooldownKey(account.ref, model)] = kind
	proxy.lastUsed[account.ref.String()] = observedAt.UnixMilli()
	proxy.mu.Unlock()
}

func isAutoSwitchCredentialFailure(kind runtimecore.FailureKind) bool {
	switch kind {
	case runtimecore.FailureCredentialRejected,
		runtimecore.FailureStaticCredentialRejected,
		runtimecore.FailureReauthenticationRequired:
		return true
	default:
		return false
	}
}

func classifyAutoSwitchOutcome(kind runtimecore.FailureKind, model string) autoSwitchFailureAction {
	switch kind {
	case runtimecore.FailureCredentialRejected,
		runtimecore.FailureStaticCredentialRejected,
		runtimecore.FailureReauthenticationRequired,
		runtimecore.FailureQuotaExhausted,
		runtimecore.FailureBillingBlocked,
		runtimecore.FailureWorkspaceDeactivated:
		return autoSwitchActionInvalidateAccount
	case runtimecore.FailureModelUnsupported:
		return autoSwitchActionBlockModel
	case runtimecore.FailurePermissionDenied,
		runtimecore.FailureRegionUnsupported:
		if strings.TrimSpace(model) == "" {
			return autoSwitchActionInvalidateAccount
		}
		return autoSwitchActionBlockModel
	case runtimecore.FailureRateLimited:
		return autoSwitchActionRateLimit
	case runtimecore.FailureUpstreamUnavailable,
		runtimecore.FailureModelOverloaded,
		runtimecore.FailureRequestTimeout:
		return autoSwitchActionTransientCooldown
	default:
		return autoSwitchActionNone
	}
}

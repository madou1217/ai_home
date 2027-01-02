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
	usagecore "github.com/madou1217/ai_home/core/accountusage"
)

type agyAutoSwitchAccount struct {
	providerID      string
	ref             accountcore.AccountRef
	displayID       string
	email           string
	token           string
	expiresAtMS     int64
	hasRefreshToken bool
	weight          float64
	remainingBPS    int
	hasRemaining    bool
	active          bool
	lastUsed        int64
}

type agyInvalidAccount struct {
	kind        runtimecore.FailureKind
	token       string
	expiresAtMS int64
	observedAt  time.Time
}

// agyAccountModelLister is implemented by the concrete account store; keeping
// it optional lets lightweight test/alternate stores omit model catalogs.
type agyAccountModelLister interface {
	ListAccountModels(ctx context.Context, accountRef accountcore.AccountRef) ([]accountapp.AccountModel, error)
}

// accountSupportsModel reports whether the account's persisted model catalog
// allows the requested model. Accounts can expose different model subsets
// (for example agy #2 lacks gemini-4-neon-*, claude-* and orchestrator models),
// so auto-switch must not fail over to an account that cannot serve the model.
// Empty/unknown catalogs stay permissive.
func (proxy *agyAutoSwitchProxy) accountSupportsModel(
	ctx context.Context,
	ref accountcore.AccountRef,
	model string,
) bool {
	trimmed := strings.TrimSpace(model)
	if proxy == nil || proxy.store == nil || trimmed == "" {
		return true
	}
	lister, ok := proxy.store.(agyAccountModelLister)
	if !ok {
		return true
	}
	models, err := lister.ListAccountModels(ctx, ref)
	if err != nil || len(models) == 0 {
		return true
	}
	for _, entry := range models {
		if !entry.Effective() {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(string(entry.ModelID())), trimmed) {
			return true
		}
	}
	return false
}

func agyAccountModelQuota(
	row accountapp.AccountOverview,
	model string,
	now time.Time,
) (weight float64, remainingBPS int, hasRemaining bool, cooldown time.Time, waitable bool, permanent bool) {
	trimmedModel := strings.TrimSpace(model)
	if trimmedModel != "" {
		if snapshot, found := row.UsageSnapshot(); found {
			for _, entry := range snapshot.Entries() {
				if entry.Scope() != usagecore.ScopeModelFamily || !strings.EqualFold(entry.ScopeKey(), trimmedModel) {
					continue
				}
				bps, hasRem := entry.RemainingBasisPoints()
				weight = 45
				if hasRem {
					clamped := int(bps)
					if clamped < 0 {
						clamped = 0
					} else if clamped > 10000 {
						clamped = 10000
					}
					remainingBPS = clamped
					hasRemaining = true
					weight = 50 + float64(clamped)/100
				}
				exhausted := entry.Availability() == usagecore.AvailabilityExhausted || (hasRem && bps == 0)
				if exhausted {
					resetAt := entry.ResetAt()
					if !resetAt.IsZero() {
						if resetAt.After(now) {
							return weight, remainingBPS, hasRemaining, resetAt, true, false
						}
						// Reset window already elapsed; do not treat stale 0% snapshot as exhausted.
						return weight, remainingBPS, hasRemaining, time.Time{}, false, false
					}
					return weight, remainingBPS, hasRemaining, time.Time{}, false, true
				}
				return weight, remainingBPS, hasRemaining, time.Time{}, false, false
			}
		}
	}

	if quota, found := row.QuotaState(); found {
		weight = 45
		if quota.HasNumericRemaining() {
			clamped := quota.RemainingBPS()
			if clamped < 0 {
				clamped = 0
			} else if clamped > 10000 {
				clamped = 10000
			}
			remainingBPS = clamped
			hasRemaining = true
			weight = 50 + float64(clamped)/100
		}
		if strings.EqualFold(quota.Status(), "exhausted") {
			return weight, remainingBPS, hasRemaining, time.Time{}, false, true
		}
		return weight, remainingBPS, hasRemaining, time.Time{}, false, false
	}

	return 45, 0, false, time.Time{}, false, false
}

func agyAdjustedWeight(account agyAutoSwitchAccount, now time.Time) float64 {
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

func (proxy *agyAutoSwitchProxy) accountUnavailable(
	ctx context.Context,
	ref accountcore.AccountRef,
	model string,
	now time.Time,
) bool {
	if proxy.accountBlockedInMemory(ref, model) {
		return true
	}
	if !proxy.accountSupportsModel(ctx, ref, model) {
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

func (proxy *agyAutoSwitchProxy) accountBlockedInMemory(
	ref accountcore.AccountRef,
	model string,
) bool {
	proxy.mu.RLock()
	defer proxy.mu.RUnlock()
	if _, invalid := proxy.invalidAccounts[ref.String()]; invalid {
		return true
	}
	if strings.TrimSpace(model) != "" {
		if _, blocked := proxy.blockedModels[autoSwitchCooldownKey(ref, model)]; blocked {
			return true
		}
	}
	return false
}

func (proxy *agyAutoSwitchProxy) prepareAttemptAccount(
	ctx context.Context,
	model string,
	triedTransient map[accountcore.AccountRef]bool,
) (agyAutoSwitchAccount, int) {
	now := proxy.now()
	account := proxy.currentAccount()
	if account.ref == "" {
		return account, 0
	}
	if proxy.manualCore.hasBypass(account.ref.String(), now) {
		return account, 0
	}

	storeFound, storeCooldown, storeUsable, refreshed, storeErr := proxy.inspectAccountInStore(ctx, account, model, now)
	if storeErr != nil {
		proxy.logf("读取 agy 账号库状态失败（agy #%s）: %v", account.displayID, storeErr)
	}
	memBlocked := proxy.accountBlockedInMemory(account.ref, model)
	memCooldown := proxy.accountUnavailable(ctx, account.ref, model, now)

	storeUnavailable := storeErr == nil && storeFound && (!storeUsable || storeCooldown.After(now))
	if storeErr == nil && storeFound && storeUsable && !storeCooldown.After(now) {
		if !proxy.isInitialAccount(account) && (refreshed.token != account.token || refreshed.expiresAtMS != account.expiresAtMS) {
			proxy.updateCurrentAccount(refreshed, true)
			account = refreshed
		} else {
			account.weight = refreshed.weight
			account.remainingBPS = refreshed.remainingBPS
			account.hasRemaining = refreshed.hasRemaining
			account.active = refreshed.active
			proxy.updateCurrentAccount(account, false)
		}
	}

	// Proactive threshold switch only moves if a healthy candidate sits above the threshold.
	if !memCooldown && !storeUnavailable && !triedTransient[account.ref] &&
		proxy.remainingThresholdBPS > 0 && account.hasRemaining && account.remainingBPS <= proxy.remainingThresholdBPS {
		if next, switched := proxy.trySwitchAboveThreshold(ctx, account, model, triedTransient); switched {
			proxy.logf(
				"余量低于阈值，自动换号：agy #%s → agy #%s（模型 %s）",
				account.displayID,
				next.displayID,
				autoSwitchModelLabel(model),
			)
			return next, 0
		}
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
			"%s，自动换号：agy #%s → agy #%s（模型 %s）",
			reason,
			account.displayID,
			next.displayID,
			autoSwitchModelLabel(model),
		)
		return next, 0
	}
	if next.ref != "" && next.ref != account.ref {
		return next, 0
	}
	if !earliest.IsZero() {
		wait := earliest.Sub(proxy.now())
		if wait <= agyAutoSwitchMaxWait {
			proxy.logf(
				"agy 账号均在短暂限流冷却中，等待至 %s 后重试",
				earliest.Local().Format("01-02 15:04:05"),
			)
			if waitErr := proxy.waitUntil(ctx, earliest); waitErr != nil {
				if errors.Is(waitErr, errAutoSwitchManualWake) {
					if cur := proxy.currentAccount(); cur.ref != "" {
						return cur, 0
					}
				}
				return agyAutoSwitchAccount{}, 0
			}
			if afterWait, waitSwitched, _ := proxy.nextAccount(ctx, account.ref, model, triedTransient); afterWait.ref != "" {
				if waitSwitched && afterWait.ref != account.ref {
					proxy.logf(
						"等待结束自动换号：agy #%s → agy #%s（模型 %s）",
						account.displayID,
						afterWait.displayID,
						autoSwitchModelLabel(model),
					)
				}
				return afterWait, 0
			}
		}
		return agyAutoSwitchAccount{}, http.StatusTooManyRequests
	}
	if storeFound && !storeUsable {
		return agyAutoSwitchAccount{}, http.StatusServiceUnavailable
	}
	if triedTransient[account.ref] {
		return agyAutoSwitchAccount{}, http.StatusBadGateway
	}
	return account, 0
}

func (proxy *agyAutoSwitchProxy) trySwitchAboveThreshold(
	ctx context.Context,
	current agyAutoSwitchAccount,
	model string,
	excluded map[accountcore.AccountRef]bool,
) (agyAutoSwitchAccount, bool) {
	proxy.switchMu.Lock()
	defer proxy.switchMu.Unlock()
	now := proxy.now()
	if latest := proxy.currentAccount(); latest.ref != "" && latest.ref != current.ref &&
		!excluded[latest.ref] &&
		!proxy.accountUnavailable(ctx, latest.ref, model, now) &&
		(!latest.hasRemaining || latest.remainingBPS > proxy.remainingThresholdBPS) {
		return latest, false
	}
	skip := make(map[accountcore.AccountRef]bool, len(excluded)+1)
	for ref, v := range excluded {
		skip[ref] = v
	}
	skip[current.ref] = true
	usable, _, err := proxy.loadCandidates(ctx, model, now, skip)
	if err != nil || len(usable) == 0 {
		return agyAutoSwitchAccount{}, false
	}
	above := make([]agyAutoSwitchAccount, 0, len(usable))
	for _, candidate := range usable {
		if !candidate.hasRemaining || candidate.remainingBPS > proxy.remainingThresholdBPS {
			above = append(above, candidate)
		}
	}
	if len(above) == 0 {
		return agyAutoSwitchAccount{}, false
	}
	sortAgyCandidates(above, now)
	chosen := above[0]
	proxy.mu.Lock()
	previous := proxy.current
	proxy.current = chosen
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[chosen.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	proxy.announceAccountSwitch(previous, chosen, model)
	return chosen, true
}

func (proxy *agyAutoSwitchProxy) updateCurrentAccount(updated agyAutoSwitchAccount, replaceCredential bool) {
	proxy.switchMu.Lock()
	defer proxy.switchMu.Unlock()
	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	if proxy.current.ref != updated.ref || !strings.EqualFold(proxy.current.providerID, updated.providerID) {
		return
	}
	if replaceCredential {
		proxy.current.token = updated.token
		proxy.current.expiresAtMS = updated.expiresAtMS
		proxy.current.hasRefreshToken = updated.hasRefreshToken
	}
	proxy.current.weight = updated.weight
	proxy.current.remainingBPS = updated.remainingBPS
	proxy.current.hasRemaining = updated.hasRemaining
	proxy.current.active = updated.active
}

func (proxy *agyAutoSwitchProxy) inspectAccountInStore(
	ctx context.Context,
	account agyAutoSwitchAccount,
	model string,
	now time.Time,
) (found bool, cooldown time.Time, usable bool, refreshed agyAutoSwitchAccount, err error) {
	if proxy.store == nil || account.ref == "" {
		return false, time.Time{}, true, account, nil
	}
	stateByRef, blocksByRef, err := proxy.loadCandidateContext(ctx)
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
			candidate, rowCooldown, _, ok := proxy.evaluateStoreOverview(ctx, row, stateByRef, blocksByRef, model, now)
			proxy.mu.RLock()
			invalidEntry, hasInvalidEntry := proxy.invalidAccounts[account.ref.String()]
			proxy.mu.RUnlock()
			if ok && hasInvalidEntry && proxy.shouldClearInvalidAccount(invalidEntry, row, candidate.token, candidate.expiresAtMS) {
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
		return true, time.Time{}, false, agyAutoSwitchAccount{}, nil
	}
	return false, time.Time{}, true, account, nil
}

func (proxy *agyAutoSwitchProxy) shouldClearInvalidAccount(
	entry agyInvalidAccount,
	row accountapp.AccountOverview,
	currentToken string,
	currentExpiresAtMS int64,
) bool {
	if isAutoSwitchCredentialFailure(entry.kind) {
		trimmedToken := strings.TrimSpace(currentToken)
		if entry.token != "" && trimmedToken != "" && trimmedToken != entry.token {
			return true
		}
		return currentExpiresAtMS > 0 && entry.expiresAtMS > 0 && currentExpiresAtMS > entry.expiresAtMS
	}
	if entry.kind == runtimecore.FailureQuotaExhausted {
		if quota, found := row.QuotaState(); found &&
			quota.CapturedAt().After(entry.observedAt) &&
			!strings.EqualFold(quota.Status(), "exhausted") &&
			(!quota.HasNumericRemaining() || quota.RemainingBPS() > 0) {
			return true
		}
		if snapshot, found := row.UsageSnapshot(); found && snapshot.CapturedAt().After(entry.observedAt) {
			for _, item := range snapshot.Entries() {
				bps, hasRem := item.RemainingBasisPoints()
				if item.Availability() != usagecore.AvailabilityExhausted && (!hasRem || bps > 0) {
					return true
				}
			}
		}
	}
	return false
}

func (proxy *agyAutoSwitchProxy) clearInvalidAccountIfMatches(
	ref accountcore.AccountRef,
	expected agyInvalidAccount,
) {
	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	if current, found := proxy.invalidAccounts[ref.String()]; found && current == expected {
		delete(proxy.invalidAccounts, ref.String())
	}
}

func (proxy *agyAutoSwitchProxy) recordInvalidAccount(
	account agyAutoSwitchAccount,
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
		proxy.invalidAccounts = make(map[string]agyInvalidAccount)
	}
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.invalidAccounts[account.ref.String()] = agyInvalidAccount{
		kind:        kind,
		token:       token,
		expiresAtMS: account.expiresAtMS,
		observedAt:  observedAt,
	}
	proxy.lastUsed[account.ref.String()] = observedAt.UnixMilli()
	proxy.mu.Unlock()
}

func (proxy *agyAutoSwitchProxy) recordBlockedModel(
	account agyAutoSwitchAccount,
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

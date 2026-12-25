package aihcli

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	codebuddyfamilycli "github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/clilaunch"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
)

// LaunchCredentialChecker 判定"某个账号的凭据能否构建该 Provider 的 CLI 启动描述"。
//
// 裸启动选号只拿得到路由/健康事实（启停、额度、429），看不到凭据形状：例如历史
// 残留的 native_auth_json 里只嵌了别的上游条目，账号看起来健康，直到规划阶段才以
// 「凭据类型不受支持」失败。这里把判定交给启动策略本身（与规划同一事实来源），
// 让选号在排名阶段就排除不可启动的账号，而不是选中之后才报错。
type LaunchCredentialChecker struct {
	store      *sqliteaccount.Store
	strategies map[string]providerlaunch.Strategy

	mu    sync.Mutex
	cache map[string]bool
}

// NewLaunchCredentialChecker 以只读方式打开账号库并装配各 Provider 的启动策略。
//
// 只读连接不做迁移、不写索引，不能与 Server 争写锁；账号行不存在或凭据损坏时
// 由 Supports 放行，交给规划阶段给出精确错误。
func NewLaunchCredentialChecker(ctx context.Context, aiHomeDir string) (*LaunchCredentialChecker, error) {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return nil, fmt.Errorf("启动凭据检查缺少 AIH 数据目录")
	}
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return nil, fmt.Errorf("创建 Provider Catalog 失败: %w", err)
	}
	store, err := sqliteaccount.OpenReadOnly(ctx, home, catalog)
	if err != nil {
		return nil, err
	}
	strategies, err := launchStrategiesByProvider()
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	return &LaunchCredentialChecker{
		store:      store,
		strategies: strategies,
		cache:      make(map[string]bool),
	}, nil
}

// launchStrategiesByProvider 复用组合根的 Native Direct 注册表（含 CodeBuddy 家族），
// 不另抄一份 Provider 名单：策略注册表是"该 Provider 有没有原生启动面"的唯一事实来源。
func launchStrategiesByProvider() (map[string]providerlaunch.Strategy, error) {
	registrations, err := newNativeLaunchStrategies()
	if err != nil {
		return nil, err
	}
	strategies := make(map[string]providerlaunch.Strategy, len(registrations)+len(codebuddyfamilystorage.ProviderIDs()))
	for _, strategy := range registrations {
		strategies[strategy.ProviderID()] = strategy
	}
	for _, providerID := range codebuddyfamilystorage.ProviderIDs() {
		strategy, err := codebuddyfamilycli.NewStrategy(providerID, codebuddyfamilystorage.SiteInternal(providerID))
		if err != nil {
			return nil, fmt.Errorf("创建 %s CLI 策略失败: %w", providerID, err)
		}
		strategies[providerID] = strategy
	}
	return strategies, nil
}

// Supports 报告账号凭据能否构建该 Provider 的 CLI 启动描述。
//
// 只有启动策略明确拒绝凭据时返回 false；没有注册策略的 Provider、账号或凭据读取
// 失败一律放行（fail open）——选号不能替规划层对基础设施问题下结论。
func (checker *LaunchCredentialChecker) Supports(ctx context.Context, providerID, accountRef string) bool {
	if checker == nil || checker.store == nil {
		return true
	}
	normalizedProvider := strings.ToLower(strings.TrimSpace(providerID))
	strategy, found := checker.strategies[normalizedProvider]
	if !found {
		return true
	}
	normalizedRef := strings.TrimSpace(accountRef)
	cacheKey := normalizedProvider + "|" + normalizedRef
	checker.mu.Lock()
	supported, decided := checker.cache[cacheKey]
	checker.mu.Unlock()
	if decided {
		return supported
	}

	ref, err := accountcore.ParseAccountRef(normalizedRef)
	if err != nil {
		return true
	}
	binding, err := checker.store.GetCredentialBinding(ctx, ref)
	if err != nil {
		return true
	}
	_, buildErr := strategy.Build(binding)
	if buildErr != nil {
		checker.mu.Lock()
		checker.cache[cacheKey] = false
		checker.mu.Unlock()
		return false
	}
	checker.mu.Lock()
	checker.cache[cacheKey] = true
	checker.mu.Unlock()
	return true
}

// Close 释放只读账号库连接；重复调用保持幂等。
func (checker *LaunchCredentialChecker) Close() error {
	if checker == nil || checker.store == nil {
		return nil
	}
	return checker.store.Close()
}

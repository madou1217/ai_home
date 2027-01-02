package webuiopenappapi

import (
	"context"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
)

// DesktopLaunchStrategy 定义单个 Provider 的桌面客户端启动策略（Strategy + Template Method）。
//
// 新增桌面 Provider（如 Doubao）只需在独立文件里嵌入 DefaultDesktopStrategy 并
// 注册到 desktopStrategyRegistry，不再改动 desktop_providers.go / desktop_hooks.go
// 或在主流程里追加 provider 分支（OCP）。
type DesktopLaunchStrategy interface {
	ProviderID() string
	ReuseRunningInstance() bool
	RestartFailedError() string
	KeychainMode() mackeychain.Mode
	KeychainErrorCode() string
	DecorateBaseEnv(p *desktopPrepContext)
	PrepareSession(p *desktopPrepContext) *Result
	PrepareProfile(p *desktopPrepContext) *Result
	PrepareResolvedLaunch(p *desktopPrepContext) *Result
	// ResolveSpawnPlan 允许策略覆写最终拉起命令；返回 (_, false) 则走默认 Chromium/Electron 方案。
	ResolveSpawnPlan(p *desktopPrepContext, env []string) (SpawnSpec, bool)
	BeforeSpawn(p *desktopPrepContext)
	AfterClose(ctx context.Context, deps NativeLauncherDependencies, req Request, snapshot AccountSnapshot, profileDir string, now time.Time)
}

// DefaultDesktopStrategy 提供通用隔离 Electron/Chromium 桌面应用的默认实现。
// 具体 Provider 只需嵌入它并覆写差异点。
type DefaultDesktopStrategy struct {
	Provider        string
	Keychain        mackeychain.Mode
	KeychainErrCode string
}

func (s DefaultDesktopStrategy) ProviderID() string          { return s.Provider }
func (s DefaultDesktopStrategy) ReuseRunningInstance() bool  { return true }
func (s DefaultDesktopStrategy) RestartFailedError() string  { return "desktop_restart_failed" }
func (s DefaultDesktopStrategy) KeychainMode() mackeychain.Mode { return s.Keychain }
func (s DefaultDesktopStrategy) KeychainErrorCode() string {
	if strings.TrimSpace(s.KeychainErrCode) != "" {
		return s.KeychainErrCode
	}
	return "desktop_keychain_unavailable"
}
func (s DefaultDesktopStrategy) DecorateBaseEnv(p *desktopPrepContext) { p.decorateIsolatedBaseEnv() }
func (s DefaultDesktopStrategy) PrepareSession(*desktopPrepContext) *Result {
	return nil
}
func (s DefaultDesktopStrategy) PrepareProfile(p *desktopPrepContext) *Result {
	if s.Keychain == mackeychain.ModeNone {
		return nil
	}
	return p.prepareMacKeychain(s.Keychain, s.KeychainErrorCode())
}
func (s DefaultDesktopStrategy) PrepareResolvedLaunch(*desktopPrepContext) *Result {
	return nil
}
func (s DefaultDesktopStrategy) ResolveSpawnPlan(*desktopPrepContext, []string) (SpawnSpec, bool) {
	return SpawnSpec{}, false
}
func (s DefaultDesktopStrategy) BeforeSpawn(*desktopPrepContext) {}
func (s DefaultDesktopStrategy) AfterClose(context.Context, NativeLauncherDependencies, Request, AccountSnapshot, string, time.Time) {
}

// desktopStrategyRegistry 保存显式注册的新策略；未注册的既有 Provider 走旧表适配，
// 保证零回归的同时为新 Provider 提供纯 OCP 扩展点。
var desktopStrategyRegistry = map[string]DesktopLaunchStrategy{}

func registerDesktopStrategy(strategy DesktopLaunchStrategy) {
	if strategy == nil {
		return
	}
	id := normalizeDesktopProvider(strategy.ProviderID())
	if id == "" {
		return
	}
	desktopStrategyRegistry[id] = strategy
}

func resolveDesktopStrategy(provider string) DesktopLaunchStrategy {
	return desktopStrategyRegistry[normalizeDesktopProvider(provider)]
}

func (p *desktopPrepContext) newMacKeychainService() *mackeychain.Service {
	return &mackeychain.Service{
		Platform: p.platformKey,
		BaseEnv:  p.baseEnv,
		Runner: mackeychain.RunnerFunc(func(ctx context.Context, name string, args []string, env []string, timeout time.Duration) mackeychain.CommandResult {
			out := p.deps.Runner.Run(ctx, name, args, RunOptions{
				Env:     env,
				Timeout: timeout,
			})
			return mackeychain.CommandResult{
				ExitCode: out.ExitCode,
				Stdout:   out.Stdout,
				Stderr:   out.Stderr,
				Err:      out.Err,
			}
		}),
	}
}

// prepareMacKeychain 用统一的 mackeychain.Service 为隔离桌面目录准备 macOS 钥匙串，
// 替代原先仅服务 CodeBuddy 家族的重复实现，并复用 deps.Runner 保持单测可注入性。
func (p *desktopPrepContext) prepareMacKeychain(mode mackeychain.Mode, errCode string) *Result {
	if p == nil || p.platformKey != "darwin" || mode == mackeychain.ModeNone {
		return nil
	}
	if strings.TrimSpace(errCode) == "" {
		errCode = "desktop_keychain_unavailable"
	}
	if err := p.newMacKeychainService().Ensure(p.ctx, mode, p.profileDir, p.hostHomeDir); err != nil {
		return &Result{
			OK:      false,
			Error:   errCode,
			Reason:  err.Error(),
			Message: launchErrorMessage(errCode),
		}
	}
	return nil
}

package egress

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
)

// strategyRuntime 是一种出口策略在运行时的三个入口。
//
// 新增策略 = StrategyDefinition + 注册一个 runtime；解析、CLI 启动、展示不再
// 各自写 mode switch。池模式因为有自己的车道/直连池状态，单独注册实现。
type strategyRuntime struct {
	Resolve func(manager *Manager, ctx context.Context, binding *agyegress.Binding, opts ResolveAccountEgressOptions) EgressResolveResult
	Launch  func(ctx context.Context, aiHomeDir, provider, accountRef string, binding *agyegress.Binding) (LaunchEgress, error)
	Display func(ctx context.Context, manager *Manager, binding *agyegress.Binding, upstream *UpstreamInfo) (kind string, proxyURL string, include bool)
}

var strategyRuntimes = map[string]strategyRuntime{}

func init() {
	for _, mode := range []string{
		agyegress.ModeDirect,
		agyegress.ModeSystem,
		agyegress.ModeTUN,
		agyegress.ModeURL,
		agyegress.ModeSSH,
	} {
		strategyRuntimes[mode] = strategyRuntime{
			Resolve: func(manager *Manager, ctx context.Context, binding *agyegress.Binding, opts ResolveAccountEgressOptions) EgressResolveResult {
				return manager.resolveNonPoolTarget(ctx, binding, opts)
			},
			Launch:  launchNonPoolStrategy,
			Display: displayNonPoolStrategy,
		}
	}
	strategyRuntimes[agyegress.ModePool] = strategyRuntime{
		Resolve: func(manager *Manager, ctx context.Context, binding *agyegress.Binding, opts ResolveAccountEgressOptions) EgressResolveResult {
			return manager.resolvePoolTarget(ctx, binding, opts)
		},
		Launch:  launchPoolStrategy,
		Display: displayPoolStrategy,
	}
}

func strategyRuntimeFor(mode string) (strategyRuntime, bool) {
	runtime, ok := strategyRuntimes[strings.ToLower(strings.TrimSpace(mode))]
	return runtime, ok
}

func launchNonPoolStrategy(ctx context.Context, aiHomeDir, provider, accountRef string, binding *agyegress.Binding) (LaunchEgress, error) {
	_ = accountRef
	resolved, err := ResolveNonPoolExit(ctx, aiHomeDir, provider, binding)
	if err != nil {
		return LaunchEgress{}, err
	}
	return LaunchEgress{Bound: true, Mode: resolved.Mode, ProxyURL: resolved.ProxyURL}, nil
}

func launchPoolStrategy(ctx context.Context, aiHomeDir, provider, accountRef string, binding *agyegress.Binding) (LaunchEgress, error) {
	ref := strings.TrimSpace(accountRef)
	_ = provider
	resolveFromState := func(state *PoolStateFile) (LaunchEgress, bool, bool) {
		if state == nil {
			return LaunchEgress{}, false, false
		}
		if ref != "" && bindingUsesSessionLanes(binding) {
			// session 策略：CLI 进程各自领一条会话车道，避免多个终端共用同一出口。
			if alloc := AcquireSessionLane(aiHomeDir, ref, state.SessionLanes[ref], os.Getpid(), nil, 0); alloc != nil && alloc.URL != "" {
				return LaunchEgress{Bound: true, Mode: agyegress.ModePool, ProxyURL: alloc.URL}, true, true
			}
		}
		if ref != "" {
			laneURL, exists := state.Lanes[ref]
			if strings.TrimSpace(laneURL) != "" {
				return LaunchEgress{Bound: true, Mode: agyegress.ModePool, ProxyURL: strings.TrimSpace(laneURL)}, true, true
			}
			// state.Lanes 显式记录为空串表示车道已计算但被拦截，无需等待直接进入回落/失败。
			if exists {
				return LaunchEgress{}, false, true
			}
		}
		return LaunchEgress{}, false, false
	}

	state, reason := ReadLivePoolState(aiHomeDir, nil)
	if out, ok, settled := resolveFromState(state); ok {
		return out, nil
	} else if !settled && isLocalAIHServerAlive(aiHomeDir) {
		// 服务刚重启时出口池在后台异步拉起，短暂等待 state.json 与车道就绪（最多 4s）。
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if ctx != nil && ctx.Err() != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
			state, reason = ReadLivePoolState(aiHomeDir, nil)
			if out, ok, settled := resolveFromState(state); ok {
				return out, nil
			} else if settled {
				break
			}
		}
	}
	if endpoint, endpointErr := SelectEndpointPoolProxy(ctx, aiHomeDir, ref, binding); endpointErr == nil && endpoint != nil {
		return LaunchEgress{Bound: true, Mode: agyegress.ModePool, ProxyURL: endpoint.ProxyURL}, nil
	}
	if state == nil {
		if reason == "" {
			reason = "egress_pool_not_running"
		}
		return LaunchEgress{}, errors.New(reason)
	}
	return LaunchEgress{}, errors.New("egress_pool_lane_not_ready")
}

func isLocalAIHServerAlive(aiHomeDir string) bool {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(home, "run", "go-server-runtime.json"))
	if err != nil || len(raw) > 64*1024 {
		return false
	}
	var identity struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(raw, &identity) != nil || identity.PID <= 0 {
		return false
	}
	return DefaultPIDAlive(identity.PID)
}

func displayNonPoolStrategy(ctx context.Context, manager *Manager, binding *agyegress.Binding, upstream *UpstreamInfo) (string, string, bool) {
	if binding == nil || upstream == nil {
		return "", "", false
	}
	resolved, err := ResolveNonPoolExit(ctx, manager.aiHomeDir, upstream.Provider, binding)
	if err != nil {
		return "", "", false
	}
	switch resolved.Mode {
	case agyegress.ModeSystem:
		return "system", "", true
	case agyegress.ModeURL:
		return "proxy", resolved.ProxyURL, true
	case agyegress.ModeSSH:
		return "ssh", resolved.ProxyURL, true
	default:
		return "direct", "", true
	}
}

func displayPoolStrategy(context.Context, *Manager, *agyegress.Binding, *UpstreamInfo) (string, string, bool) {
	// 池的网络出口由 BuildUpstreamsView 的车道/直连池逻辑展示。
	return "", "", false
}

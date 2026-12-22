package egress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

var errPoolLaneBlocked = errors.New("egress_pool_lane_blocked")

var errPoolLaneOverflow = errors.New(laneOverflowReason)

func poolLaneDenial(state *PoolStateFile, ref string) error {
	if state == nil {
		return nil
	}
	lane, exists := state.Lanes[ref]
	if !exists {
		return nil
	}
	if state.LaneOverflow[ref] {
		return errPoolLaneOverflow
	}
	if strings.TrimSpace(lane) == "" || lane == state.ProxyURL {
		return errPoolLaneBlocked
	}
	return nil
}

// 只在车道缺失时返回 ("", nil)。显式空值是规划器拒绝，优先于尚未清理的会话车道。
func poolLaneFromState(state *PoolStateFile, home, ref string, session bool, pid int, pidAlive func(int) bool, nowMS int64) (string, error) {
	if state == nil || ref == "" {
		return "", nil
	}
	if !poolLanesCurrent(home, state) {
		return "", errPoolGenerationChanged
	}
	if err := poolLaneDenial(state, ref); err != nil {
		return "", err
	}
	if session && state.Lanes[ref] != "" {
		if alloc := AcquireSessionLane(home, ref, state.SessionLanes[ref], pid, pidAlive, nowMS); alloc != nil && alloc.URL != "" {
			return alloc.URL, nil
		}
	}
	return strings.TrimSpace(state.Lanes[ref]), nil
}

func launchPoolStrategy(ctx context.Context, aiHomeDir, provider, accountRef string, binding *agyegress.Binding) (LaunchEgress, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ref := strings.TrimSpace(accountRef)
	// 服务刚重启时池在后台异步拉起，只对缺失的车道短暂等待。
	deadline := time.Now().Add(4 * time.Second)
	var reason string
	for {
		if err := ctx.Err(); err != nil {
			return LaunchEgress{}, err
		}
		state, unavailable := ReadLivePoolState(aiHomeDir, nil)
		lane, err := poolLaneFromState(state, aiHomeDir, ref, bindingUsesSessionLanes(binding), os.Getpid(), nil, 0)
		if err != nil && !errors.Is(err, errPoolGenerationChanged) {
			return LaunchEgress{}, err
		}
		if lane != "" {
			return LaunchEgress{Bound: true, Mode: agyegress.ModePool, ProxyURL: lane}, nil
		}
		if !time.Now().Before(deadline) || !isLocalAIHServerAlive(aiHomeDir) {
			reason = firstNonEmpty(unavailable, "egress_pool_lane_not_ready")
			break
		}
		select {
		case <-ctx.Done():
			return LaunchEgress{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	endpoint, err := selectEndpointPoolProxy(ctx, aiHomeDir, ref, provider, binding, true, nil)
	if err != nil {
		return LaunchEgress{}, fmt.Errorf("%s: %w", reason, err)
	}
	return LaunchEgress{Bound: true, Mode: agyegress.ModePool, ProxyURL: endpoint.ProxyURL}, nil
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

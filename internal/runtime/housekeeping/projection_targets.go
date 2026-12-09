package housekeeping

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/application/providerruntime"
	runtimeprojection "github.com/madou1217/ai_home/internal/runtime/accountprojection"
)

// DefaultProjectionTargetInterval 是投影宿主目标巡检的默认周期（1 分钟）。
// 宿主共享目录被外部删除后，已经在跑的长驻 CLI 不会重新走 Prepare，
// 只会在下一次 MkdirAll 上拿到 EEXIST；一分钟内补回目标即可让它自愈。
const DefaultProjectionTargetInterval = time.Minute

// MinProjectionTargetInterval 是允许的最小巡检周期，避免过密的目录扫描。
const MinProjectionTargetInterval = 15 * time.Second

// ProjectionTargetLogger 是投影目标巡检的日志出口。
type ProjectionTargetLogger interface {
	Info(message string)
	Warn(message string)
}

// PolicySource 按 Provider 提供投影策略；生产实现是 providerstorage.Registry。
type PolicySource interface {
	Policy(providerID string) (appprojection.Policy, bool)
}

// ProjectionTargetGuardOptions 配置投影宿主目标的周期自愈。
type ProjectionTargetGuardOptions struct {
	// AIHomeDir 是 AI Home 数据目录（通常为 ~/.ai_home）。
	AIHomeDir string
	// HostHome 是宿主家目录；为空时回落到 os.UserHomeDir。
	HostHome string
	// Policies 是 Provider 投影策略来源，必填。
	Policies PolicySource
	// Interval 为巡检周期，小于 MinProjectionTargetInterval 时向上夹紧。
	Interval time.Duration
	// Logger 可为空，为空时静默运行。
	Logger ProjectionTargetLogger
}

// ProjectionTargetRepairSummary 描述一轮巡检的结果计数。
type ProjectionTargetRepairSummary struct {
	Scanned  int
	Repaired int
	Failed   int
}

// ProjectionTargetGuard 周期性检查 fake HOME 投影里的托管链接目标是否仍在宿主上，
// 缺失时调用与启动路径相同的 EnsureProjectionTargets 补回空目录。
// 它只修复结构，不写凭据、不迁移或删除账号数据。
type ProjectionTargetGuard struct {
	aiHomeDir string
	hostHome  string
	policies  PolicySource
	interval  time.Duration
	logger    ProjectionTargetLogger

	mu      sync.Mutex
	started bool
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

// NewProjectionTargetGuard 创建投影目标巡检守护；Policies 为空时退化为不启动。
func NewProjectionTargetGuard(options ProjectionTargetGuardOptions) *ProjectionTargetGuard {
	interval := options.Interval
	if interval <= 0 {
		interval = DefaultProjectionTargetInterval
	} else if interval < MinProjectionTargetInterval {
		interval = MinProjectionTargetInterval
	}
	return &ProjectionTargetGuard{
		aiHomeDir: strings.TrimSpace(options.AIHomeDir),
		hostHome:  strings.TrimSpace(options.HostHome),
		policies:  options.Policies,
		interval:  interval,
		logger:    options.Logger,
	}
}

// Start 启动后台巡检协程；目录或策略缺失、重复启动时返回 false。
func (guard *ProjectionTargetGuard) Start(ctx context.Context) bool {
	if guard == nil || guard.aiHomeDir == "" || guard.policies == nil {
		return false
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if guard.started {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stopCh := make(chan struct{})
	guard.started = true
	guard.stopCh = stopCh
	guard.wg.Add(1)
	go guard.loop(ctx, stopCh)
	return true
}

// Stop 停止后台巡检并等待协程退出。
func (guard *ProjectionTargetGuard) Stop() bool {
	if guard == nil {
		return false
	}
	guard.mu.Lock()
	if !guard.started {
		guard.mu.Unlock()
		return false
	}
	stopCh := guard.stopCh
	guard.started = false
	guard.stopCh = nil
	close(stopCh)
	guard.mu.Unlock()
	guard.wg.Wait()
	return true
}

// RunNow 立即执行一轮巡检；只对确有缺失目标的投影调用投影执行器。
func (guard *ProjectionTargetGuard) RunNow(ctx context.Context) ProjectionTargetRepairSummary {
	summary := ProjectionTargetRepairSummary{}
	if guard == nil || guard.aiHomeDir == "" || guard.policies == nil {
		return summary
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return summary
	}
	hostHome := guard.hostHome
	if hostHome == "" {
		hostHome, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(hostHome) == "" {
		return summary
	}
	base := filepath.Join(guard.aiHomeDir, "run", "auth-projections")
	providers, err := os.ReadDir(base)
	if err != nil {
		return summary
	}
	for _, providerEntry := range providers {
		if err := ctx.Err(); err != nil {
			return summary
		}
		if !providerEntry.IsDir() {
			continue
		}
		policy, ok := guard.policies.Policy(providerEntry.Name())
		if !ok || policy.Mode != appprojection.ModeFakeHome {
			continue
		}
		accounts, readErr := os.ReadDir(filepath.Join(base, providerEntry.Name()))
		if readErr != nil {
			continue
		}
		for _, accountEntry := range accounts {
			if err := ctx.Err(); err != nil {
				return summary
			}
			if !accountEntry.IsDir() {
				continue
			}
			root := providerruntime.ResolveCLIAuthProjectionDir(
				filepath.Join(base, providerEntry.Name(), accountEntry.Name()), providerEntry.Name(),
			)
			if root == "" {
				continue
			}
			summary.Scanned++
			if !projectionTargetsMissing(policy, root, hostHome, guard.aiHomeDir) {
				continue
			}
			if err := runtimeprojection.EnsureProjectionTargets(policy, root, hostHome, guard.aiHomeDir); err != nil {
				summary.Failed++
				if guard.logger != nil {
					guard.logger.Warn("投影目标自愈失败: provider=" + providerEntry.Name() + " account=" + accountEntry.Name() + ": " + err.Error())
				}
				continue
			}
			summary.Repaired++
		}
	}
	if summary.Repaired > 0 && guard.logger != nil {
		guard.logger.Info("投影目标自愈完成: repaired=" + strconv.Itoa(summary.Repaired) + " failed=" + strconv.Itoa(summary.Failed))
	}
	return summary
}

// projectionTargetsMissing 判断投影的宿主映射根或预创建目录是否有缺失；
// 只在确有缺失时触发完整修复，避免对健康投影反复执行结构操作。
func projectionTargetsMissing(policy appprojection.Policy, root string, hostHome string, aiHomeDir string) bool {
	for _, mapping := range policy.ProjectionRoots {
		parts := append([]string{hostHome}, mapping.To...)
		hostRoot := filepath.Join(parts...)
		if !withinDir(hostHome, hostRoot) {
			continue
		}
		if missingPath(hostRoot) {
			return true
		}
		for _, name := range policy.PrecreatedDirectories {
			if missingPath(filepath.Join(hostRoot, name)) {
				return true
			}
		}
		if len(policy.SharedAnchors) == 0 || aiHomeDir == "" ||
			len(policy.NativeRoot) == 0 || !segmentsEqual(policy.NativeRoot, mapping.From) {
			continue
		}
		for _, anchor := range policy.SharedAnchors {
			stable := filepath.Join(append([]string{aiHomeDir}, anchor.Path...)...)
			if missingPath(stable) {
				return true
			}
			if !isDirectSymlinkTo(filepath.Join(hostRoot, anchor.Entry), stable) {
				return true
			}
			projectionParts := append([]string{root}, mapping.From...)
			projectionParts = append(projectionParts, anchor.Entry)
			if !isDirectSymlinkTo(filepath.Join(projectionParts...), stable) {
				return true
			}
		}
	}
	return false
}

// isDirectSymlinkTo 判断 path 本身是否直接指向 target。不能跟随整条链接链：
// 投影 -> 宿主安装目录 -> 稳定目录虽然最终解析一致，但宿主安装目录被删除时
// 投影仍会悬空，必须改写成直接指向稳定目录。
func isDirectSymlinkTo(path string, target string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	destination, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(destination) {
		destination = filepath.Join(filepath.Dir(path), destination)
	}
	return filepath.Clean(destination) == filepath.Clean(target)
}

// segmentsEqual 比较两段相对路径是否完全一致。
func segmentsEqual(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func missingPath(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// withinDir 保证策略给出的映射目标不会逃出宿主家目录。
func withinDir(base string, target string) bool {
	cleanBase := filepath.Clean(base)
	cleanTarget := filepath.Clean(target)
	if cleanTarget == cleanBase {
		return true
	}
	return strings.HasPrefix(cleanTarget, cleanBase+string(os.PathSeparator))
}

func (guard *ProjectionTargetGuard) loop(ctx context.Context, stopCh chan struct{}) {
	defer guard.wg.Done()
	// 启动时先跑一轮：进程重启后尽快补回上一次删除留下的悬空目标。
	_ = guard.RunNow(ctx)
	timer := time.NewTimer(guard.interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-timer.C:
			_ = guard.RunNow(ctx)
			timer.Reset(guard.interval)
		}
	}
}

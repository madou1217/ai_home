package housekeeping

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

const (
	// DefaultCodexRuntimeGCInterval 是旧 Codex generation 清理的默认巡检周期。
	DefaultCodexRuntimeGCInterval = 6 * time.Hour
	// MinCodexRuntimeGCInterval 是允许的最小巡检间隔，避免频繁扫盘与枚举进程。
	MinCodexRuntimeGCInterval = time.Hour
)

// CodexRuntimeGCLogger 接收单轮 Codex runtime 清理结果与告警。
type CodexRuntimeGCLogger interface {
	Info(message string)
	Warn(message string)
}

// CodexRuntimeGCOptions 配置 AIH 管理的 Codex runtime generation 清理。
type CodexRuntimeGCOptions struct {
	// HostHome 是宿主 HOME；runtime 位于 <home>/.local/share/aih-cli/codex。
	HostHome string
	// Interval 为巡检周期，小于最小值时向上夹紧。
	Interval time.Duration
	// Logger 可为空，为空时静默运行。
	Logger CodexRuntimeGCLogger
	// Prune 允许替换清理实现，可为空（默认使用 codexruntime.Prune）。
	Prune func(string) (codexruntime.PruneReport, error)
}

// CodexRuntimeGC 周期性删除不在 current/previous、且没有进程引用的旧 generation。
// 它只清理可安全回收的目录，安装事务持锁或进程枚举失败时都会跳过。
type CodexRuntimeGC struct {
	hostHome string
	interval time.Duration
	logger   CodexRuntimeGCLogger
	prune    func(string) (codexruntime.PruneReport, error)

	mu      sync.Mutex
	started bool
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

// NewCodexRuntimeGC 创建 Codex runtime 清理调度器。
func NewCodexRuntimeGC(options CodexRuntimeGCOptions) *CodexRuntimeGC {
	interval := options.Interval
	if interval <= 0 {
		interval = DefaultCodexRuntimeGCInterval
	} else if interval < MinCodexRuntimeGCInterval {
		interval = MinCodexRuntimeGCInterval
	}
	prune := options.Prune
	if prune == nil {
		prune = func(home string) (codexruntime.PruneReport, error) {
			choice, err := installsource.Read(home, "codex", "cli")
			if err != nil {
				return codexruntime.PruneReport{}, err
			}
			if choice != nil && choice.RetireLegacyCodex {
				return codexruntime.Retire(home)
			}
			return codexruntime.Prune(home)
		}
	}
	return &CodexRuntimeGC{
		hostHome: strings.TrimSpace(options.HostHome),
		interval: interval,
		logger:   options.Logger,
		prune:    prune,
	}
}

// Start 启动后台巡检；HostHome 为空或重复启动时返回 false。
func (gc *CodexRuntimeGC) Start(ctx context.Context) bool {
	if gc == nil || gc.hostHome == "" {
		return false
	}
	gc.mu.Lock()
	defer gc.mu.Unlock()
	if gc.started {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stopCh := make(chan struct{})
	gc.started = true
	gc.stopCh = stopCh
	gc.wg.Add(1)
	go gc.loop(ctx, stopCh)
	return true
}

// Stop 停止后台巡检并等待协程退出。
func (gc *CodexRuntimeGC) Stop() bool {
	if gc == nil {
		return false
	}
	gc.mu.Lock()
	if !gc.started {
		gc.mu.Unlock()
		return false
	}
	stopCh := gc.stopCh
	gc.started = false
	gc.stopCh = nil
	close(stopCh)
	gc.mu.Unlock()
	gc.wg.Wait()
	return true
}

// RunNow 立即执行一轮清理；与安装事务的锁竞争由 codexruntime.Prune 处理。
func (gc *CodexRuntimeGC) RunNow(ctx context.Context) (codexruntime.PruneReport, error) {
	var report codexruntime.PruneReport
	if gc == nil || gc.hostHome == "" {
		return report, ErrInvalidOptions
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report, err := gc.prune(gc.hostHome)
	if err != nil {
		if gc.logger != nil {
			gc.logger.Warn("Codex runtime 清理告警: " + err.Error())
		}
		return report, err
	}
	if report.Busy {
		return report, nil
	}
	if gc.logger != nil && (len(report.Removed) > 0 || len(report.Failed) > 0 || len(report.SkippedInUse) > 0) {
		gc.logger.Info(fmt.Sprintf(
			"Codex runtime 清理完成: removed=%d kept=%d inUse=%d failed=%d freedMB=%d",
			len(report.Removed), len(report.Kept), len(report.SkippedInUse), len(report.Failed), report.FreedBytes/(1<<20),
		))
	}
	return report, nil
}

func (gc *CodexRuntimeGC) loop(ctx context.Context, stopCh chan struct{}) {
	defer gc.wg.Done()
	// 启动先跑一轮：服务重启/重复部署时 6 小时周期可能等不到。
	_, _ = gc.RunNow(ctx)
	timer := time.NewTimer(gc.interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-timer.C:
			_, _ = gc.RunNow(ctx)
			timer.Reset(gc.interval)
		}
	}
}

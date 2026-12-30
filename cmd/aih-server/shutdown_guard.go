package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
)

// shutdownHardCeiling 从优雅关闭开始（首次退出信号或管理端 cancel）算起的绝对退出上限。
// 必须小于 launchd plist 的 ExitTimeOut(45s) 与新实例 AcquireAccountWriterLease 的等待上限(45s)，
// 确保旧进程在 launchd 强杀 AI Home.app 服务包装器之前自行退出，新实例随即拿到 writer 租约。
const shutdownHardCeiling = 42 * time.Second

// writerLeaseCloseWindow 是显式关闭 writer 租约（等待 l.mu / 活跃 Guard.Do）的时间上限。
// 超时后由随后的进程退出释放 OS flock。
const writerLeaseCloseWindow = 2 * time.Second

// newServerShutdownContext gives the server one ordered OS-signal owner. The
// first signal cancels a live context; only a signal observed after cancellation
// reaches the force-exit guard. A management cancellation starts the same hard
// ceiling, and its next signal is still a force request. Never drain-and-guess a
// duplicated signal queue: it could discard a real second signal.
func newServerShutdownContext(parent context.Context, ceiling time.Duration, exit func(int)) (context.Context, context.CancelFunc, func()) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	forceSignals := make(chan os.Signal, 4)
	stopGuard := installHardShutdownGuardWithSignals(ctx, forceSignals, ceiling, exit)
	stopSignals, signalsJoined := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(signalsJoined)
		for {
			select {
			case received := <-signals:
				if ctx.Err() == nil {
					cancel()
					continue
				}
				select {
				case forceSignals <- received:
				case <-stopSignals:
					return
				}
			case <-stopSignals:
				return
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			signal.Stop(signals)
			close(stopSignals)
			<-signalsJoined
			stopGuard()
		})
	}
	return ctx, cancel, stop
}

// installHardShutdownGuard 在 ctx 取消（优雅关闭开始）后启动硬退出守卫：
//   - ceiling 到期 run 仍未返回：调用 exit(0)，由内核终止全部残留 goroutine 并原子释放 flock；
//   - 关闭窗口内收到第二个 SIGINT/SIGTERM：立即调用 exit(0)。
//
// 退出码固定为 0：plist KeepAlive.SuccessfulExit=false 会把非零退出当作崩溃并在 ThrottleInterval
// 后重新拉起旧二进制，与新实例争抢端口和 canonical-account-writer.lock。
// 返回幂等的 stop 函数；正常路径退出前调用它会停止计时器并解除信号订阅。
func installHardShutdownGuard(ctx context.Context, ceiling time.Duration, exit func(int)) func() {
	return installHardShutdownGuardWithSignals(ctx, nil, ceiling, exit)
}

func installHardShutdownGuardWithSignals(
	ctx context.Context,
	signals <-chan os.Signal,
	ceiling time.Duration,
	exit func(int),
) func() {
	if ctx == nil {
		ctx = context.Background()
	}
	if ceiling <= 0 {
		ceiling = shutdownHardCeiling
	}
	if exit == nil {
		exit = os.Exit
	}
	var ownedSigCh chan os.Signal
	input := signals
	if input == nil {
		ownedSigCh = make(chan os.Signal, 4)
		signal.Notify(ownedSigCh, os.Interrupt, syscall.SIGTERM)
		input = ownedSigCh
	}
	stopCh := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		// 阶段一：等待优雅关闭开始（首次信号触发 signalCtx，或管理端 requestShutdown 触发 ctx）。
		select {
		case <-ctx.Done():
		case <-stopCh:
			return
		}
		// 阶段二：优雅关闭进行中；硬超时或二次信号立即 exit(0)。
		timer := time.NewTimer(ceiling)
		defer timer.Stop()
		select {
		case <-timer.C:
			exit(0)
		case <-input:
			exit(0)
		case <-stopCh:
			return
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			close(stopCh)
			if ownedSigCh != nil {
				signal.Stop(ownedSigCh)
			}
			<-finished
		})
	}
}

// closeWriterLeaseBounded 有界关闭 writer 租约，防止 Lease.Close 卡在活跃 Guard.Do 持有的 l.mu 上。
func closeWriterLeaseBounded(writer *accountwriterlease.Lease, budget time.Duration) error {
	if writer == nil {
		return nil
	}
	if budget <= 0 {
		budget = writerLeaseCloseWindow
	}
	done := make(chan error, 1)
	go func() { done <- writer.Close() }()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return fmt.Errorf("close writer lease exceeded %s: %w", budget, context.DeadlineExceeded)
	}
}

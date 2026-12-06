package aihserver

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
)

func (options Options) accountWriter(ctx context.Context) (*accountwriterlease.Lease, error) {
	if options.AccountWriterLease == nil {
		return AcquireAccountWriterLease(ctx, options.AIHomeDir)
	}
	root, err := filepath.Abs(options.AIHomeDir)
	if err != nil {
		return nil, err
	}
	borrowed, err := options.AccountWriterLease.Borrow(root)
	if err != nil {
		return nil, err
	}
	return options.AccountWriterLease, borrowed.Close()
}

// AcquireAccountWriterLease 等待上一次 Server 退出时释放的单写者租约。
//
// 守护进程会在旧实例优雅关闭期间立即拉起新实例：旧实例仍持有租约时，
// 立即失败会造成 “backup_core_writer_busy” 启动风暴。这里做有界等待，
// 让重启自然交接；超过上限仍返回原始错误，避免掩盖真正的占用者。
func AcquireAccountWriterLease(ctx context.Context, home string) (*accountwriterlease.Lease, error) {
	deadline := time.Now().Add(45 * time.Second)
	for {
		lease, err := accountwriterlease.Acquire(home)
		if err == nil {
			return lease, nil
		}
		if !errors.Is(err, accountwriterlease.ErrBusy) || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

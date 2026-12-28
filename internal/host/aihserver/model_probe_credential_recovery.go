package aihserver

import (
	"context"
	"errors"
	"time"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/runtime/tokenrefreshdaemon"
)

// modelRecoveryRuntime 为账号模型恢复装饰器补充凭据恢复能力。
//
// 上游模型目录探测成功就是「当前凭据仍被接受」的直接证据：解除进程内
// credentials_updated 阻塞，同时清掉持久化的 auth_invalid 文档。
type modelRecoveryRuntime struct {
	runtime serverAccountRuntime
	store   *sqliteaccount.Store
}

func (recovery modelRecoveryRuntime) ClearAccountBlock(
	ctx context.Context,
	accountRef accountcore.AccountRef,
	trigger runtimecore.RecoveryTrigger,
) error {
	return recovery.runtime.ClearAccountBlock(ctx, accountRef, trigger)
}

func (recovery modelRecoveryRuntime) ClearModelBlocks(
	ctx context.Context,
	accountRef accountcore.AccountRef,
	modelIDs []runtimecore.ModelID,
	trigger runtimecore.RecoveryTrigger,
) error {
	return recovery.runtime.ClearModelBlocks(ctx, accountRef, modelIDs, trigger)
}

func (recovery modelRecoveryRuntime) RecoverCredentialRejection(
	ctx context.Context,
	accountRef accountcore.AccountRef,
) error {
	if recovery.runtime == nil || !accountRef.IsValid() {
		return nil
	}
	var errs []error
	if recovery.store != nil {
		if _, err := tokenrefreshdaemon.ClearAccountAuthInvalid(
			ctx,
			recovery.store,
			recovery.runtime,
			accountRef,
			time.Now(),
		); err != nil {
			errs = append(errs, err)
		}
		_ = recovery.store.DeleteAccountBlock(ctx, accountRef, runtimecore.FailureReauthenticationRequired)
	}
	if err := recovery.runtime.ClearAccountBlock(
		ctx,
		accountRef,
		runtimecore.RecoveryCredentialsUpdated,
	); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// credentialRotationCleanup 在静态密钥更新后同时清理进程内阻塞与持久化认证失效。
//
// ForgetAccount 没有上下文参数：使用有界后台上下文完成数据库状态清理，失败不改变
// 已经提交的凭据轮换结果。
type credentialRotationCleanup struct {
	runtime serverAccountRuntime
	store   *sqliteaccount.Store
}

func (cleanup credentialRotationCleanup) ForgetAccount(accountRef accountcore.AccountRef) {
	if cleanup.runtime == nil {
		return
	}
	cleanup.runtime.ForgetAccount(accountRef)
	if cleanup.store == nil || !accountRef.IsValid() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = tokenrefreshdaemon.ClearAccountAuthInvalid(
		ctx,
		cleanup.store,
		cleanup.runtime,
		accountRef,
		time.Now(),
	)
	_ = cleanup.store.DeleteAccountBlock(ctx, accountRef, runtimecore.FailureReauthenticationRequired)
}

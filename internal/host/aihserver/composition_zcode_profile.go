package aihserver

import (
	"context"
	"net/http"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/adapters/accounts/zcodeprofile"
)

// newZcodeProfileRefresher 创建 zcode bigmodel 身份补全器（getCustomerInfo）。
//
// 复用 OAuth 客户端（带账号出口决策的 transport）；请求结果只改 user_info 身份元数据，
// 不触碰 token/代际。
func newZcodeProfileRefresher(
	store *sqliteaccount.Store,
	client *http.Client,
) (*zcodeprofile.Refresher, error) {
	return zcodeprofile.New(store, zcodeprofile.Options{Client: client})
}

// startZcodeProfileRefresh 在服务启动后异步补全已有 zcode 账号的身份。
//
// 网络请求不进入账号列表首帧；TTL（6h）与失败节流（10min）由 Refresher 控制。
func startZcodeProfileRefresh(
	ctx context.Context,
	refresher *zcodeprofile.Refresher,
	store *sqliteaccount.Store,
) {
	if ctx == nil || refresher == nil || store == nil {
		return
	}
	go func() {
		accounts, err := store.ListStatusAccounts(ctx)
		if err != nil {
			return
		}
		for _, account := range accounts {
			if ctx.Err() != nil {
				return
			}
			if account.ProviderID() != "zcode" {
				continue
			}
			_, _ = refresher.Refresh(ctx, account.Ref())
		}
	}()
}

// refreshZcodeProfileAsync 在登录写入账号后异步触发一次补全，不阻塞作业终态。
func refreshZcodeProfileAsync(
	ctx context.Context,
	refresher *zcodeprofile.Refresher,
	accountRef accountcore.AccountRef,
) {
	if refresher == nil || !accountRef.IsValid() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, _ = refresher.Refresh(refreshCtx, accountRef)
	}()
}

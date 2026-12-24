package sqliteaccount

// 凭据变更观察者：主账号凭据成功落库后，让宿主把同一真实账号同步到它的
// 客户端绑定（国内站 codebuddycn / workbuddycn）。账号库本身不知道 Provider
// 共享语义；具体同步由组合根注入，写事务之外执行且失败只记日志，不能把一次
// 已提交的主凭据更新变成失败。

import (
	"context"
	"log"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// CredentialChangeHook 在主账号凭据成功替换/重新认证后调用。
type CredentialChangeHook func(ctx context.Context, ref accountcore.AccountRef, credential accountapp.Credential) error

type credentialMirrorGuardKey struct{}

// SetCredentialMirror 安装凭据变更观察者；组合根启动时调用一次。
func (store *Store) SetCredentialMirror(hook CredentialChangeHook) {
	if store == nil {
		return
	}
	store.credentialMirror = hook
}

// notifyCredentialChanged 在写事务外通知观察者。
//
// 观察者内部的二次写入会带上 guard，避免 A→B 同步时再触发 B→A 的递归。
func (store *Store) notifyCredentialChanged(
	ctx context.Context,
	ref accountcore.AccountRef,
	credential accountapp.Credential,
) {
	if store == nil || store.credentialMirror == nil || credential == nil || !ref.IsValid() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if guarded, _ := ctx.Value(credentialMirrorGuardKey{}).(bool); guarded {
		return
	}
	hookCtx, cancel := context.WithTimeout(
		context.WithValue(context.WithoutCancel(ctx), credentialMirrorGuardKey{}, true),
		5*time.Second,
	)
	defer cancel()
	if err := store.credentialMirror(hookCtx, ref, credential); err != nil {
		log.Printf("[accounts] shared binding credential sync failed: %v", err)
	}
}

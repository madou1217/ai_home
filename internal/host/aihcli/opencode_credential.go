package aihcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/opencode/authstore"
	"github.com/madou1217/ai_home/internal/runtime/providercli/sessionchat"
)

// ensureOpenCodeActiveCredential 把本次启动的 OAuth 账号切到共享凭据库的 active 位。
//
// opencode v2 的 OAuth 登录使用共享 opencode.db 的 credential 表；
// 不切换的话，后启动的账号会静默复用上一次激活账号的凭据（实测 #13 跑成了 #12）。
// v1 布局继续走 auth.json，不做 db 操作。
func (app *App) ensureOpenCodeActiveCredential(ctx context.Context, plan providerlaunch.LaunchPlan) error {
	spec, ok := plan.Native()
	if !ok {
		return nil
	}
	lookupEnv := app.lookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	gatewayContext, _ := lookupEnv("AIH_OPENCODE_GATEWAY")
	if sessionchat.ResolveOpenCodeLayout(gatewayContext).StandaloneFlag == "" {
		return nil
	}
	credential, ok := spec.RevealCredential().(*accountcore.NativeCredential)
	if !ok || credential == nil || !strings.EqualFold(strings.TrimSpace(credential.ProviderID()), "opencode") {
		// 静态 API Key 不包含需要切换的原生 OAuth 行。
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(credential.AuthKind()), "oauth") {
		// 原生 API grant 使用自己的凭据投影，不能冒充 OAuth 或切换宿主登录行。
		return nil
	}
	snapshot, err := authstore.SnapshotFromCredential(credential.Payload())
	if err != nil {
		return fmt.Errorf("opencode 账号凭据无法同步到 CLI 凭据库: %w", err)
	}
	binary := "opencode"
	if app.cliLifecycle != nil {
		if resolved := strings.TrimSpace(app.cliLifecycle.Resolve("opencode", "opencode")); resolved != "" {
			binary = resolved
		}
	}
	runner := authstore.Runner{Binary: binary, Env: os.Environ()}
	if _, err := runner.EnsureActive(ctx, snapshot); err != nil {
		if errors.Is(err, authstore.ErrRowMissing) {
			return fmt.Errorf(
				"opencode 凭据库里没有账号 %s 的登录行；请先用官方 CLI 登录（aih opencode login 或 opencode auth login）后重试。AIH 不会复制或迁移凭据",
				snapshot.Email,
			)
		}
		return fmt.Errorf(
			"opencode 账号切换失败（%s）：%w；可用 `opencode auth list` 检查凭据库，或升级 opencode CLI 后重试",
			snapshot.Email, err,
		)
	}
	return nil
}

package requirementruntime

import (
	"context"
	"errors"
	"fmt"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// CheckStageAccount only reads the public account projection. It must not
// launch Codex, refresh credentials, enumerate models or pick another account.
func (d *WorkDispatcher) CheckStageAccount(ctx context.Context, provider, ref string) error {
	id, err := accountcore.ParseAccountRef(ref)
	if err != nil || provider != "codex" {
		return errors.New("请绑定有效的本地 Codex 账号")
	}
	if d == nil || d.Accounts == nil {
		return errors.New("本地账号服务不可用")
	}
	overview, err := d.Accounts.GetAccountOverview(ctx, id)
	if errors.Is(err, accountapp.ErrAccountNotFound) {
		return errors.New("找不到绑定的本地 Codex 账号")
	}
	if err != nil {
		return errors.New("暂时无法核对绑定账号状态")
	}
	account := overview.Account()
	if !account.IsValid() || account.Ref() != id || account.ProviderID() != provider {
		return errors.New("绑定账号与本地 Codex 身份不匹配")
	}
	if !account.Enabled() {
		return fmt.Errorf("固定的 Codex 账号 #%s 已禁用", account.CLIAccountID())
	}
	if !overview.HasCredential() {
		return fmt.Errorf("固定的 Codex 账号 #%s 缺少凭据", account.CLIAccountID())
	}
	return nil
}

package requirementruntime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// The dispatcher never receives tokens, raw upstream responses or launch plans.
type StageCredentials interface {
	InspectLaunchCredential(context.Context, string, accountcore.AccountRef) (bool, error)
	PrepareLaunchCredential(context.Context, string, accountcore.AccountRef) error
}

func (d *WorkDispatcher) stageAccount(ctx context.Context, provider, ref string) (accountcore.Account, error) {
	var none accountcore.Account
	id, err := accountcore.ParseAccountRef(ref)
	if err != nil || provider != "codex" {
		return none, errors.New("请绑定有效的本地 Codex 账号")
	}
	if d == nil || d.Accounts == nil {
		return none, errors.New("本地账号服务不可用")
	}
	overview, err := d.Accounts.GetAccountOverview(ctx, id)
	if errors.Is(err, accountapp.ErrAccountNotFound) {
		return none, errors.New("找不到绑定的本地 Codex 账号")
	}
	if err != nil {
		return none, errors.New("暂时无法核对绑定账号状态")
	}
	account := overview.Account()
	if !account.IsValid() || account.Ref() != id || account.ProviderID() != provider {
		return none, errors.New("绑定账号与本地 Codex 身份不匹配")
	}
	if !account.Enabled() {
		return none, fmt.Errorf("固定的 Codex 账号 #%s 已禁用", account.CLIAccountID())
	}
	if !overview.HasCredential() {
		return none, fmt.Errorf("固定的 Codex 账号 #%s 缺少凭据", account.CLIAccountID())
	}
	if d.stageCredentials == nil {
		return none, errors.New("本地账号凭据核对服务不可用")
	}
	return account, nil
}

func stageCredentialError(account accountcore.Account, err error) error {
	if err == nil {
		return nil
	}
	label := "固定的 Codex 账号 #" + account.CLIAccountID().String()
	switch {
	case errors.Is(err, accountcredentials.ErrReauthenticationRequired):
		return errors.New(label + " 授权已失效，请到账号管理用原账号重新登录")
	case errors.Is(err, accountapp.ErrReauthenticationIdentityMismatch), errors.Is(err, accountcredentials.ErrCredentialIdentityChanged):
		return errors.New(label + " 身份不匹配，请核对原账号并重新登录")
	case errors.Is(err, accountcredentials.ErrRefreshUnavailable), errors.Is(err, accountcredentials.ErrRefreshRejected):
		return errors.New(label + " 授权暂时无法刷新，请检查网络或稍后重试")
	default:
		return errors.New(label + " 凭据暂时无法核对")
	}
}

// Board reads and final claim checks are strictly local. Only preflight may
// attempt normal renewal, never a forced refresh or an account substitution.
func (d *WorkDispatcher) CheckStageAccount(ctx context.Context, provider, ref string) (bool, error) {
	account, err := d.stageAccount(ctx, provider, ref)
	if err != nil {
		return false, err
	}
	due, err := d.stageCredentials.InspectLaunchCredential(ctx, provider, account.Ref())
	return due, stageCredentialError(account, err)
}

func (d *WorkDispatcher) prepareStageAccount(ctx context.Context, provider, ref string) error {
	account, err := d.stageAccount(ctx, provider, ref)
	if err != nil {
		return err
	}
	due, err := d.stageCredentials.InspectLaunchCredential(ctx, provider, account.Ref())
	if err == nil && due {
		err = d.stageCredentials.PrepareLaunchCredential(ctx, provider, account.Ref())
	}
	return stageCredentialError(account, err)
}

// A renewal owns no requirement, reservation or continuation. Every caller
// must start a fresh preflight; even a successful refresh cannot launch work.
type stageRenewals struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	active map[string]bool
	wg     sync.WaitGroup
	notify func()
}

func (d *WorkDispatcher) SetStageCredentials(ctx context.Context, credentials StageCredentials, notify func()) {
	ctx, cancel := context.WithCancel(ctx)
	d.stageCredentials = credentials
	d.renewals = &stageRenewals{ctx: ctx, cancel: cancel, active: make(map[string]bool), notify: notify}
}

func (d *WorkDispatcher) RequestStageRenewal(provider, ref string) {
	r := d.renewals
	if r == nil || provider != "codex" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Bound pending I/O regardless of board size. Excess work remains on
	// the board for another tick, never in an unbounded channel.
	if r.ctx.Err() != nil || r.active[ref] || len(r.active) >= 4 {
		return
	}
	r.active[ref] = true
	r.wg.Go(func() {
		ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
		defer cancel()
		// The shared resolver owns generation-scoped failure suppression.
		// The next board read derives the current error, not a cached copy.
		_ = d.prepareStageAccount(ctx, provider, ref)
		r.mu.Lock()
		delete(r.active, ref)
		r.mu.Unlock()
		if r.notify != nil && r.ctx.Err() == nil {
			r.notify()
		}
	})
}

func (d *WorkDispatcher) StopStageRenewals() {
	if r := d.renewals; r != nil {
		r.mu.Lock()
		r.cancel()
		r.mu.Unlock()
		r.wg.Wait()
	}
}

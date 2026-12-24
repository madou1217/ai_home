// Package credentialregister 把已解码的原生凭据写入账号库。
//
// 家族登录（internal/host/aihlogin）与通用 CLI 登录（internal/host/clilogin）
// 共用这一条注册路径：同一身份走原子凭据替换，新身份注册并分配 CLI 序号。
// notice 只输出「登录成功」提示，不包含任何凭据内容。
package credentialregister

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/accountscope"
)

// ErrInvalidInput 表示注册缺少账号库、Provider 合同或凭据。
var ErrInvalidInput = errors.New("账号注册参数无效")

// ErrSharedAccountExists 表示同一真实账号已经以另一个 Provider 入库。
//
// 国内站 CodeBuddy / WorkBuddy 共用同一账号体系，只应有一行账号；显式登录也
// 必须去重，否则账号页会再次出现两张卡片。
var ErrSharedAccountExists = errors.New("该账号已在同站点的其他 Provider 登录")

// SharedAccountExistsError 携带已存在账号的公开身份，不含任何凭据。
type SharedAccountExistsError struct {
	ProviderID   string
	CLIAccountID int64
	AccountRef   string
}

func (err *SharedAccountExistsError) Error() string {
	if err == nil {
		return ErrSharedAccountExists.Error()
	}
	return fmt.Sprintf("%s：已作为 %s #%d（%s）入库，国内站 CodeBuddy / WorkBuddy 共用同一账号，无需重复登录；如需改用当前 Provider，请先删除已有账号",
		ErrSharedAccountExists.Error(), err.ProviderID, err.CLIAccountID, err.AccountRef)
}

func (err *SharedAccountExistsError) Unwrap() error { return ErrSharedAccountExists }

// Register 把一次登录得到的凭据落进账号库并返回账号。
//
// 已存在同一身份（DeriveAccountRef 相同）时不新增行：只做凭据原子替换，
// 保留原有 CLI 序号与用户设置。notice 为空时静默。
func Register(
	ctx context.Context,
	store *sqliteaccount.Store,
	catalog *providers.Catalog,
	credential accountapp.Credential,
	profile accountapp.PublicProfile,
	notice io.Writer,
) (accountcore.Account, error) {
	if store == nil || catalog == nil || credential == nil {
		return accountcore.Account{}, ErrInvalidInput
	}
	accountRef, err := accountcore.DeriveAccountRef(credential)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("派生登录账号身份失败: %w", err)
	}
	// 已存在同一身份时走原子凭据替换；只有新身份才注册。
	if overview, overviewErr := store.GetAccountOverview(ctx, accountRef); overviewErr == nil {
		if err := replaceExisting(ctx, store, catalog, accountRef, credential, profile); err != nil {
			return accountcore.Account{}, err
		}
		account := overview.Account()
		writeNotice(notice, account)
		return account, nil
	} else if !errors.Is(overviewErr, accountapp.ErrAccountNotFound) {
		return accountcore.Account{}, fmt.Errorf("检查登录账号是否存在失败: %w", overviewErr)
	}
	// 国内站同一 uid 只允许一行账号：第二个客户端的显式登录返回「已存在」，
	// 不再新建一张卡片。同一 Provider 的重复登录已在上面的 accountRef 分支处理。
	if shared, found, sharedErr := findSharedAccount(ctx, store, credential); sharedErr != nil {
		return accountcore.Account{}, sharedErr
	} else if found {
		return accountcore.Account{}, &SharedAccountExistsError{
			ProviderID:   shared.ProviderID(),
			CLIAccountID: shared.CLIAccountID().Int64(),
			AccountRef:   shared.Ref().String(),
		}
	}
	request, err := accountapp.NewRegistrationRequest(catalog, credential, profile, time.Now())
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("构造账号注册请求失败: %w", err)
	}
	account, err := store.RegisterNew(ctx, request)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("注册登录账号失败: %w", err)
	}
	writeNotice(notice, account)
	return account, nil
}

func writeNotice(notice io.Writer, account accountcore.Account) {
	if notice == nil {
		return
	}
	_, _ = fmt.Fprintf(notice, "登录成功: %s #%d (%s)\n",
		account.ProviderID(), account.CLIAccountID().Int64(), account.Ref())
}

// overviewPageLimit 防止异常数据把一次共享身份查找变成无限翻页。
const overviewPageLimit = 100

// findSharedAccount 查找与本次登录属于同一国内站真实账号、但已存在于另一个
// Provider 下的账号。只有携带共享 scope 的凭据（国内站 CodeBuddy / WorkBuddy）
// 才会触发扫描；同一 Provider 的重复登录由 accountRef 分支处理。
func findSharedAccount(
	ctx context.Context,
	store *sqliteaccount.Store,
	credential accountapp.Credential,
) (accountcore.Account, bool, error) {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return accountcore.Account{}, false, nil
	}
	scope := accountscope.Shared(native.ProviderID(), native.Payload())
	if scope == "" {
		return accountcore.Account{}, false, nil
	}
	cursor := accountcore.AccountRef("")
	for page := 0; page < overviewPageLimit; page++ {
		query, err := accountapp.NewOverviewQuery(cursor, accountapp.MaxOverviewLimit)
		if err != nil {
			return accountcore.Account{}, false, err
		}
		batch, err := store.ListAccountOverviews(ctx, query)
		if err != nil {
			return accountcore.Account{}, false, fmt.Errorf("读取已有账号失败: %w", err)
		}
		if len(batch) == 0 {
			return accountcore.Account{}, false, nil
		}
		for _, overview := range batch {
			account := overview.Account()
			providerID := strings.ToLower(strings.TrimSpace(account.ProviderID()))
			if providerID == "" || providerID == native.ProviderID() {
				continue
			}
			if providerID != "codebuddycn" && providerID != "workbuddycn" {
				continue
			}
			snapshot, snapErr := store.GetCredentialSnapshot(ctx, account.Ref())
			if snapErr != nil {
				continue
			}
			existing, ok := snapshot.Credential().(*accountcore.NativeCredential)
			if !ok || existing == nil {
				continue
			}
			if accountscope.Shared(existing.ProviderID(), existing.Payload()) == scope {
				return account, true, nil
			}
		}
		if len(batch) < accountapp.MaxOverviewLimit {
			return accountcore.Account{}, false, nil
		}
		next := batch[len(batch)-1].Account().Ref()
		if next == "" || next == cursor {
			return accountcore.Account{}, false, nil
		}
		cursor = next
	}
	return accountcore.Account{}, false, nil
}

func replaceExisting(
	ctx context.Context,
	store *sqliteaccount.Store,
	catalog *providers.Catalog,
	accountRef accountcore.AccountRef,
	credential accountapp.Credential,
	profile accountapp.PublicProfile,
) error {
	snapshot, err := store.GetCredentialSnapshot(ctx, accountRef)
	if err != nil {
		return fmt.Errorf("读取现有登录凭据失败: %w", err)
	}
	now := time.Now()
	if !now.After(snapshot.UpdatedAt()) {
		now = snapshot.UpdatedAt().Add(time.Millisecond)
	}
	replacement, err := accountapp.NewCredentialReplacement(snapshot, credential, now)
	if err != nil {
		return fmt.Errorf("构造登录凭据替换失败: %w", err)
	}
	if err := store.ReplaceCredential(ctx, replacement); err != nil {
		return fmt.Errorf("更新登录凭据失败: %w", err)
	}
	if profile != nil {
		profileSnapshot, snapshotErr := accountapp.NewProfileSnapshot(catalog, profile, now)
		if snapshotErr != nil {
			return fmt.Errorf("构造登录资料失败: %w", snapshotErr)
		}
		if err := store.UpsertProfile(ctx, profileSnapshot); err != nil {
			return fmt.Errorf("更新登录资料失败: %w", err)
		}
	}
	return nil
}

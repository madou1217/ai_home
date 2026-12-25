// Package credentialregister 把已解码的原生凭据写入账号库。
//
// 家族登录（internal/host/aihlogin）与通用 CLI 登录（internal/host/clilogin）
// 共用这一条注册路径：同一身份走原子凭据替换，新身份注册并分配 CLI 序号。
// notice 只输出「登录成功」提示，不包含任何凭据内容。
package credentialregister

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/accountscope"
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/sharedrouting"
)

// ErrInvalidInput 表示注册缺少账号库、Provider 合同或凭据。
var ErrInvalidInput = errors.New("账号注册参数无效")

// Register 把一次登录得到的凭据落进账号库并返回账号。
//
// 已存在同一身份（DeriveAccountRef 相同）时不新增行：只做凭据原子替换，
// 保留原有 CLI 序号与用户设置。国内站同一真实账号还会同步另一个客户端
// Provider 的绑定（凭据直接复用，不需要用户再登录一次）。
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
	account, err := registerOne(ctx, store, catalog, credential, profile, notice)
	if err != nil {
		return accountcore.Account{}, err
	}
	// 绑定是同一账号的另一个客户端入口，失败不应让本次登录变失败（主账号
	// 已经可用）；把原因写进 notice，CLI/WebUI 都能看到。
	if bindErr := registerSharedBinding(ctx, store, catalog, credential, account, notice); bindErr != nil && notice != nil {
		_, _ = fmt.Fprintf(notice, "共享账号绑定失败（不影响本次登录）: %v\n", bindErr)
	}
	return account, nil
}

// Reauthenticate 把一次刚完成的交互式登录凭据写回指定目标账号。
//
// 与 Register 的差别：必须命中 targetRef——新凭据身份或 Provider 与目标不一致时
// 返回 ErrReauthenticationIdentityMismatch，绝不新建另一个账号；同身份时走
// ReauthenticateLogin 原子替换凭据并清理旧凭据用量。
func Reauthenticate(
	ctx context.Context,
	store *sqliteaccount.Store,
	catalog *providers.Catalog,
	targetRef accountcore.AccountRef,
	credential accountapp.Credential,
	profile accountapp.PublicProfile,
	notice io.Writer,
) (accountcore.Account, error) {
	if store == nil || catalog == nil || credential == nil || !targetRef.IsValid() {
		return accountcore.Account{}, ErrInvalidInput
	}
	reauthenticator, err := accountapp.NewReauthenticator(catalog, store, time.Now)
	if err != nil {
		return accountcore.Account{}, fmt.Errorf("创建账号重新认证用例失败: %w", err)
	}
	account, err := reauthenticator.ReauthenticateLogin(ctx, targetRef, credential, profile)
	if err != nil {
		return accountcore.Account{}, err
	}
	writeNotice(notice, account)
	if bindErr := registerSharedBinding(ctx, store, catalog, credential, account, notice); bindErr != nil && notice != nil {
		_, _ = fmt.Fprintf(notice, "共享账号绑定失败（不影响本次登录）: %v\n", bindErr)
	}
	return account, nil
}

// registerOne 只处理单个 Provider 的注册/替换，不触发共享绑定。
func registerOne(
	ctx context.Context,
	store *sqliteaccount.Store,
	catalog *providers.Catalog,
	credential accountapp.Credential,
	profile accountapp.PublicProfile,
	notice io.Writer,
) (accountcore.Account, error) {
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

// registerSharedBinding 把本次登录的凭据复用到国内站的另一个客户端 Provider。
//
// 国内站 codebuddycn / workbuddycn 是同一 uid 的两个客户端入口：任一侧登录都
// 应让另一侧立刻可用（实测工作台 token 可直接驱动另一个客户端）。这里把同一
// 份原生凭据按目标 Provider 重新解码后注册/更新绑定；目标 Provider 的账号页
// 由实时视图折叠到同一张卡片。
func registerSharedBinding(
	ctx context.Context,
	store *sqliteaccount.Store,
	catalog *providers.Catalog,
	credential accountapp.Credential,
	primary accountcore.Account,
	notice io.Writer,
) error {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return nil
	}
	if accountscope.Shared(native.ProviderID(), native.Payload()) == "" {
		return nil
	}
	sibling := sharedSiblingProvider(native.ProviderID())
	if sibling == "" {
		return nil
	}
	envelope, err := json.Marshal(map[string]json.RawMessage{"native_auth_json": native.Payload()})
	if err != nil {
		return fmt.Errorf("构造共享凭据 envelope 失败: %w", err)
	}
	defer clear(envelope)
	siblingCredential, _, err := nativeaccount.NewDecoder().Decode(sibling, envelope)
	if err != nil {
		return fmt.Errorf("解码 %s 共享凭据失败: %w", sibling, err)
	}
	account, err := registerOne(ctx, store, catalog, siblingCredential, nil, nil)
	if err != nil {
		return err
	}
	if roleErr := sharedrouting.Apply(ctx, store,
		sharedrouting.Member{Provider: primary.ProviderID(), Ref: primary.Ref()},
		sharedrouting.Member{Provider: account.ProviderID(), Ref: account.Ref()},
	); roleErr != nil {
		return roleErr
	}
	if notice != nil {
		_, _ = fmt.Fprintf(notice, "同一账号已复用为 %s #%d (%s)\n",
			account.ProviderID(), account.CLIAccountID().Int64(), account.Ref())
	}
	return nil
}

func sharedSiblingProvider(providerID string) string {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "codebuddycn":
		return "workbuddycn"
	case "workbuddycn":
		return "codebuddycn"
	default:
		return ""
	}
}

func writeNotice(notice io.Writer, account accountcore.Account) {
	if notice == nil {
		return
	}
	_, _ = fmt.Fprintf(notice, "登录成功: %s #%d (%s)\n",
		account.ProviderID(), account.CLIAccountID().Int64(), account.Ref())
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

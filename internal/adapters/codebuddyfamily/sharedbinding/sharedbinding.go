// Package sharedbinding 把国内站主账号的凭据变更同步到另一个客户端绑定。
//
// codebuddycn 与 workbuddycn 是同一 OneID 的两个客户端入口。任一侧通过官方
// refresh / 投影 Capture / 重新认证换到新 token 后，绑定侧必须拿到同一代
// 凭据，否则长期闲置的客户端会在 token 过期后无法启动。账号库只在写事务外
// 通知「凭据已变更」，这里负责：
//   - 只处理国内站共享家族的原生凭据；
//   - 按凭据里的 issuer/domain/uid 识别同一真实账号（accountscope）；
//   - 用目标 Provider 重新解码同一份 payload（两个客户端共用凭据形状）；
//   - 只在新凭据代际更新时 CAS 回写，避免覆盖绑定侧更新的 token。
package sharedbinding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/accountscope"
)

// Store 是同步所需的最小端口（*sqliteaccount.Store 实现）。
type Store interface {
	GetCredentialSnapshot(ctx context.Context, ref accountcore.AccountRef) (accountapp.CredentialSnapshot, error)
	ReplaceCredential(ctx context.Context, replacement accountapp.CredentialReplacement) error
}

// Mirror 把主账号的新凭据同步到同站的另一个客户端绑定。
type Mirror struct {
	store Store
	now   func() time.Time
}

// New 创建镜像器。
func New(store Store) *Mirror {
	return &Mirror{store: store, now: time.Now}
}

// Apply 是 CredentialChangeHook 的实现。
func (mirror *Mirror) Apply(
	ctx context.Context,
	_ accountcore.AccountRef,
	credential accountapp.Credential,
) error {
	if mirror == nil || mirror.store == nil || credential == nil {
		return nil
	}
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return nil
	}
	if accountscope.Shared(native.ProviderID(), native.Payload()) == "" {
		return nil
	}
	sibling := siblingProvider(native.ProviderID())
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
	siblingNative, ok := siblingCredential.(*accountcore.NativeCredential)
	if !ok || siblingNative == nil {
		return nil
	}
	siblingRef, err := accountcore.DeriveAccountRef(siblingNative)
	if err != nil {
		return nil
	}
	snapshot, err := mirror.store.GetCredentialSnapshot(ctx, siblingRef)
	if err != nil {
		if errors.Is(err, accountapp.ErrCredentialNotFound) {
			return nil
		}
		return err
	}
	stored, ok := snapshot.Credential().(*accountcore.NativeCredential)
	if !ok || stored == nil {
		return nil
	}
	// 绑定侧可能已经由客户端自己刷新到更新的一代；只接受严格更新的凭据。
	newer, ordered := siblingNative.NewerThan(stored)
	if !ordered || !newer {
		return nil
	}
	updatedAt := mirror.now()
	if !updatedAt.After(snapshot.UpdatedAt()) {
		updatedAt = snapshot.UpdatedAt().Add(time.Millisecond)
	}
	replacement, err := accountapp.NewCredentialReplacement(snapshot, siblingNative, updatedAt)
	if err != nil {
		return err
	}
	return mirror.store.ReplaceCredential(ctx, replacement)
}

func siblingProvider(providerID string) string {
	switch providerID {
	case "codebuddycn":
		return "workbuddycn"
	case "workbuddycn":
		return "codebuddycn"
	default:
		return ""
	}
}

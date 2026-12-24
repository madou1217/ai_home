// Package sharedrouting 固定国内站共享账号的路由角色。
//
// codebuddycn 与 workbuddycn 是同一 uid 的两个客户端入口：两个账号行都要保留
// （启动/投影各用各的），但网关路由只应保留一个真实账号的主入口，否则同一上游
// 账号会在家族池里被当成两个候选重复加权。
//
// 角色：codebuddycn 是主入口（CLI 能力与模型目录最完整），workbuddycn 只作为
// 客户端绑定。用户手动设置的排除（原因不是本系统标记）保持不动。
package sharedrouting

import (
	"context"
	"strings"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// Reason 是绑定行的手动排除原因。
const Reason = "shared-account-binding"

// Store 是角色写入所需的最小端口（*sqliteaccount.Store 实现）。
type Store interface {
	RoutingManualExclusion(ctx context.Context, ref accountcore.AccountRef) (bool, string, error)
	SetRoutingExclusion(ctx context.Context, ref accountcore.AccountRef, excluded bool, reason string, updatedAt time.Time) error
}

// Member 是国内站共享账号的一个 Provider 绑定。
type Member struct {
	Provider string
	Ref      accountcore.AccountRef
}

// Apply 按国内站角色写入路由排除：workbuddycn 排除，codebuddycn 清除本系统标记。
// 不存在/已删除的账号（例如并发删除）忽略；真实 I/O 错误向上返回。
func Apply(ctx context.Context, store Store, members ...Member) error {
	if store == nil {
		return nil
	}
	now := time.Now()
	for _, member := range members {
		if !member.Ref.IsValid() {
			continue
		}
		excluded, reason, err := store.RoutingManualExclusion(ctx, member.Ref)
		if err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(member.Provider)) {
		case "workbuddycn":
			if excluded && reason != Reason {
				continue
			}
			if err := store.SetRoutingExclusion(ctx, member.Ref, true, Reason, now); err != nil {
				if isMissingAccount(err) {
					continue
				}
				return err
			}
		case "codebuddycn":
			if excluded && reason == Reason {
				if err := store.SetRoutingExclusion(ctx, member.Ref, false, "", now); err != nil {
					if isMissingAccount(err) {
						continue
					}
					return err
				}
			}
		}
	}
	return nil
}

func isMissingAccount(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "not found") || strings.Contains(text, "不存在")
}

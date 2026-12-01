// Package clinestorage 是 Cline 的账号投影策略与凭据物化适配器。
//
// 策略对齐 Node lib/runtime/provider-storage-policy.js 的 cline 条目与
// launch-profile/cline-strategy.js：
//   - CLINE_DIR / CLINE_DATA_DIR 指向账号投影的 .cline；
//   - providers.json 是整库文档（含别的 Provider 密钥），只搬运 cline 槽位；
//   - 不共享宿主条目：凭据库与 secrets.json 都是账号私有。
package clinestorage

import (
	"github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// ProviderID 是 Cline 的规范 Provider ID。
const ProviderID = "cline"

// Policy 返回 Cline 的投影策略。
func Policy() accountprojection.Policy {
	root := providerroot.NativeRoot(ProviderID)
	return accountprojection.Policy{
		Provider:        ProviderID,
		Mode:            accountprojection.ModeConfigDir,
		NativeRoot:      root,
		RuntimeHomeRoot: providerroot.RuntimeHome(ProviderID),
		AuthArtifacts: []accountprojection.Artifact{
			{
				Field:  "auth",
				Path:   providerroot.NativePath(ProviderID, "data", "settings", "providers.json"),
				Format: accountprojection.FormatJSON,
			},
		},
		PrivateArtifacts: []accountprojection.PathSpec{
			{Path: []string{"electron-user-data"}},
			{Path: providerroot.NativePath(ProviderID, "data", "settings")},
			{Path: providerroot.NativePath(ProviderID, "data", "secrets.json")},
			{Path: []string{"Library", "Keychains"}},
		},
		// 会话不属于账号（Node 同口径：宿主 `cline /history` 与 `aih cline` 看到同一批）；
		// 凭据库 settings/providers.json 与 secrets.json 仍保持账号私有。
		SharedHostDataRoots: []accountprojection.SharedLink{
			{Projection: providerroot.NativePath(ProviderID, "data", "sessions"), Host: providerroot.NativePath(ProviderID, "data", "sessions")},
			{Projection: providerroot.NativePath(ProviderID, "data", "db", "sessions.db"), Host: providerroot.NativePath(ProviderID, "data", "db", "sessions.db")},
			{Projection: providerroot.NativePath(ProviderID, "data", "db", "session-search.db"), Host: providerroot.NativePath(ProviderID, "data", "db", "session-search.db")},
			{Projection: providerroot.NativePath(ProviderID, "data", "checkpoint-scratch"), Host: providerroot.NativePath(ProviderID, "data", "checkpoint-scratch")},
		},
		Env: []accountprojection.EnvBinding{
			{Key: "CLINE_DIR", Base: accountprojection.EnvBaseProjectionRoot, Path: providerroot.NativeRoot(ProviderID)},
			{Key: "CLINE_DATA_DIR", Base: accountprojection.EnvBaseProjectionRoot, Path: providerroot.NativePath(ProviderID, "data")},
		},
		AttachmentSubdir: []string{"tmp", "model", "images"},
	}
}

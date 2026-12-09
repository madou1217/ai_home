// Package agystorage 是 Antigravity（agy）的账号投影策略与凭据物化适配器。
//
// 策略对齐 Node lib/runtime/provider-storage-policy.js 的 agy 条目与
// launch-profile/agy-strategy.js：
//   - HOME 就是账号沙箱（agy 把 OAuth 写死在 $HOME/.gemini/antigravity-cli）；
//   - XDG/AppData/设置指针重指到宿主上的 Provider 运行 home；
//   - 会话与知识类条目（brain/conversations/...）仍与宿主共享，凭据文件保持私有。
package agystorage

import (
	"github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// ProviderID 是 Antigravity 的规范 Provider ID。
const ProviderID = "agy"

// runtimeHomeTarget 返回「宿主运行 home 下再加一段路径」的映射目标。
func runtimeHomeTarget(segments ...string) []string {
	return append(providerroot.RuntimeHome(ProviderID), segments...)
}

// sharedNames 是与会话/知识相关的共享条目（对齐 Node 的 sharedEntries，bin 除外）。
// bin 不在此列：CLI 每次 run_command 都会 MkdirAll 它；宿主目标被外部删除后
// 共享链接会悬空，CLI 自己的 MkdirAll 会拿到 EEXIST 并永久阻塞 shell 注入。
// Go 侧用 LocalDirectories 为每个账号保留真实目录；Node 投影已不参与 agy 启动。
var sharedNames = []string{
	"brain", "conversations", "knowledge", "scratch", "implicit",
	"builtin", "cache", "log", "updater",
}

// Policy 返回 Antigravity 的投影策略。
func Policy() accountprojection.Policy {
	root := providerroot.NativeRoot(ProviderID)
	return accountprojection.Policy{
		Provider:        ProviderID,
		Mode:            accountprojection.ModeFakeHome,
		NativeRoot:      root,
		RuntimeHomeRoot: runtimeHomeTarget(),
		AuthArtifacts: []accountprojection.Artifact{
			{
				Field:  "oauthToken",
				Path:   providerroot.NativePath(ProviderID, "antigravity-oauth-token"),
				Format: accountprojection.FormatJSON,
			},
			{
				Field:    "email",
				Path:     providerroot.NativePath(ProviderID, "email.cache"),
				Format:   accountprojection.FormatText,
				Optional: true,
			},
		},
		PrivateArtifacts: []accountprojection.PathSpec{
			{Path: []string{"electron-user-data"}},
			{Path: []string{"Library", "Keychains"}},
		},
		// 只保留启动必需的两条映射：agy 的会话/知识库在 .gemini/antigravity-cli 下
		// （与宿主共享），其余 $HOME 子项落到 Provider 运行 home 的 home/ 命名空间。
		// 工具链缓存（.cache/go/.npm 等）不在这里逐项声明：fake HOME 的默认层
		// （sharedcache.Links）会统一链回宿主，账号只隔离凭据。
		ProjectionRoots: []accountprojection.Mapping{
			{From: append([]string{}, root...), To: append([]string{}, root...)},
			{From: []string{}, To: runtimeHomeTarget("home")},
		},
		SharedEntries:  append([]string{}, sharedNames...),
		SessionEntries: []string{"brain", "conversations"},
		// bin 必须是投影内的真实目录：不链接宿主，宿主安装目录被删除也不会
		// 让 CLI 的 MkdirAll 拿到 EEXIST。
		LocalDirectories:      []string{"bin"},
		PrecreatedDirectories: append([]string{}, sharedNames...),
		// XDG/设置指针落在宿主上的 Provider 运行 home；EnvBaseHostHome + 完整路径
		// 才能带上 .aih-runtime-home（HostNativeRoot 只到 ~/.gemini/antigravity-cli）。
		Env: []accountprojection.EnvBinding{
			{Key: "HOME", Base: accountprojection.EnvBaseProjectionRoot},
			{Key: "USERPROFILE", Base: accountprojection.EnvBaseProjectionRoot},
			{Key: "XDG_CONFIG_HOME", Base: accountprojection.EnvBaseHostHome, Path: runtimeHomeTarget("xdg", "config")},
			{Key: "XDG_DATA_HOME", Base: accountprojection.EnvBaseHostHome, Path: runtimeHomeTarget("xdg", "data")},
			{Key: "XDG_STATE_HOME", Base: accountprojection.EnvBaseHostHome, Path: runtimeHomeTarget("xdg", "state")},
			{Key: "XDG_CACHE_HOME", Base: accountprojection.EnvBaseHostHome, Path: runtimeHomeTarget("xdg", "cache")},
			{Key: "GEMINI_CLI_SYSTEM_SETTINGS_PATH", Base: accountprojection.EnvBaseHostHome, Path: runtimeHomeTarget(providerroot.ConfigPath(ProviderID, "settings.json")...)},
		},
		AttachmentSubdir: []string{"tmp", "model", "images"},
	}
}

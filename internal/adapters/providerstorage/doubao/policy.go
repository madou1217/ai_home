// Package doubaostorage 是豆包（Doubao Desktop + 官方 doubao-cli）的账号投影策略与凭据物化适配器。
//
// 2027-01-02 macOS 真机实测确认：
//   - doubao-cli 与 Doubao.app 在 macOS 上通过 NSSearchPathForDirectoriesInDomains
//     访问 Library/Application Support/{doubao_cli,Doubao}，需要同时设置 HOME 与
//     CFFIXED_USER_HOME 指向账号投影根目录才能彻底隔离宿主机；
//   - 两者均把固定键名凭据写入默认钥匙串（com.bytedance.doubao-cli.session.v1 /
//     Doubao Browser Safe Storage / BDdr_doubao），因此每个账号必须在投影根目录内
//     维护独立的解锁钥匙串（Library/Keychains/aih-account.keychain-db），既消除
//     "keychain not found" 弹窗，又保证多账号互不覆盖。
package doubaostorage

import (
	"github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// ProviderID 是豆包的规范 Provider ID。
const ProviderID = "doubao"

// SessionKeychainService 是官方 doubao-cli 保存设备身份与会话的 macOS Keychain service 名。
const SessionKeychainService = "com.bytedance.doubao-cli.session.v1"

// Policy 返回豆包的伪 HOME 隔离投影策略。
func Policy() accountprojection.Policy {
	root := providerroot.NativeRoot(ProviderID)
	return accountprojection.Policy{
		Provider: ProviderID,
		Mode:     accountprojection.ModeFakeHome,
		NativeRoot: root,
		AuthArtifacts: []accountprojection.Artifact{
			{
				Field:    "session",
				Path:     providerroot.NativePath(ProviderID, "session.json"),
				Format:   accountprojection.FormatJSON,
				Optional: true,
			},
		},
		PrivateArtifacts: []accountprojection.PathSpec{
			{Path: []string{"electron-user-data"}},
			{Path: []string{"Library", "Keychains"}},
			{Path: []string{"Library", "Preferences", "com.apple.security.plist"}},
			{Path: []string{"Library", "Application Support", "Doubao"}},
			{Path: []string{"Library", "Application Support", "doubao_cli"}},
			{Path: []string{"Library", ".iphonems"}},
			{Path: []string{".aih-runtime"}},
			{Path: []string{"tmp"}},
		},
		Env: []accountprojection.EnvBinding{
			{Key: "HOME", Base: accountprojection.EnvBaseProjectionRoot},
			{Key: "USERPROFILE", Base: accountprojection.EnvBaseProjectionRoot},
			{Key: "CFFIXED_USER_HOME", Base: accountprojection.EnvBaseProjectionRoot},
			{Key: "TMPDIR", Base: accountprojection.EnvBaseProjectionRoot, Path: []string{"tmp"}},
			{Key: "DOUBAO_USER_DATA_DIR", Base: accountprojection.EnvBaseProjectionRoot, Path: []string{"electron-user-data"}},
		},
		AttachmentSubdir: []string{"tmp", "model", "images"},
	}
}

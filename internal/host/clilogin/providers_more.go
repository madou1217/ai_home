package clilogin

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// 这里放「单文件凭据」Provider 的登录适配：CLI 在一次性运行目录里完成 OAuth 后
// 把 auth.json 落盘，直接包成 native_auth_json 交给 nativeaccount 解码。
// 多文件/整库 Provider（cline/kimi/qoder/kiro）仍需各自的槽位合并与证据构造，暂不在此列。

func init() {
	providerSpecs["grok"] = providerSpec{layout: grokLoginLayout, readCredential: jsonFieldCredential("auth"), networkProbeURL: "https://auth.x.ai/oauth2/token"}
	providerSpecs["opencode"] = providerSpec{
		layout:              openCodeLoginLayout,
		readCredential:      openCodeCredential,
		readCredentialSince: openCodeCredentialSince,
		networkProbeURL:     "https://opencode.ai/console/auth/device/token",
		// 登录命令本身不需要后台 service：不带 --standalone 时 CLI 会去连/拉起
		// 固定端口（49374）的托管 service，宿主已有 service 时直接报端口占用。
		loginArgs: func(args []string) []string {
			return append([]string{"--standalone"}, args...)
		},
	}
}

// grokLoginLayout：HOME 与 GROK_HOME 都指向一次性目录，宿主 XAI/GROK 变量全部剥掉。
func grokLoginLayout(_ *providers.Catalog, hostHomeDir, runtimeDir string) (string, map[string]string, error) {
	env := baseEnvironment(hostHomeDir)
	env["HOME"] = runtimeDir
	env["USERPROFILE"] = runtimeDir
	env["GROK_HOME"] = filepath.Join(runtimeDir, providerroot.ConfigDir("grok"))
	for _, key := range []string{"XAI_API_KEY", "XAI_BASE_URL"} {
		delete(env, key)
	}
	return filepath.Join(runtimeDir, providerroot.ConfigDir("grok")), env, nil
}

// openCodeLoginLayout：opencode v2 的登录态写在共享 opencode.db（运行时也读同一份）。
//
// 不能再像 v1 那样把 XDG_DATA_HOME 隔离到一次性目录：那会让 CLI 把凭据写进一个
// 随后被丢弃的新库，AIH 只能再"导入"回共享库——那就是迁移复制。这里登录直接用
// 宿主数据根，写入方始终是官方 CLI 自己，AIH 只读取登录产物。
func openCodeLoginLayout(_ *providers.Catalog, hostHomeDir, _ string) (string, map[string]string, error) {
	env := baseEnvironment(hostHomeDir)
	dataHome := filepath.Join(hostHomeDir, ".local", "share")
	env["XDG_DATA_HOME"] = dataHome
	env["XDG_CONFIG_HOME"] = filepath.Join(hostHomeDir, ".config")
	env["XDG_STATE_HOME"] = filepath.Join(hostHomeDir, ".local", "state")
	for _, key := range []string{
		"OPENCODE_API_KEY", "OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR",
		"OPENCODE_CONFIG_CONTENT", "OPENCODE_SERVER_PASSWORD", "OPENCODE_SERVER_USERNAME",
	} {
		delete(env, key)
	}
	return filepath.Join(dataHome, "opencode"), env, nil
}

// jsonFieldCredential 读取 configDir/auth.json 并包成 { field: <document> }。
func jsonFieldCredential(field string) func(string) ([]byte, error) {
	return func(configDir string) ([]byte, error) {
		raw, err := os.ReadFile(filepath.Join(configDir, "auth.json"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, ErrCredentialMissing
			}
			return nil, err
		}
		if len(strings.TrimSpace(string(raw))) == 0 || len(raw) > 1024*1024 || !json.Valid(raw) {
			return nil, ErrCredentialMissing
		}
		payload, err := json.Marshal(map[string]json.RawMessage{field: raw})
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]json.RawMessage{"native_auth_json": payload})
	}
}

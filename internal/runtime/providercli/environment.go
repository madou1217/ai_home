package providercli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/application/providerruntime"
	"github.com/madou1217/ai_home/application/serverconfig"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// applyEnvironment 把不可变补丁应用到父进程环境，并消除重复变量。
func applyEnvironment(base []string, patch providerlaunch.EnvironmentPatch) []string {
	values := make(map[string]string, len(base)+len(patch.SetNames()))
	names := make(map[string]string, len(base)+len(patch.SetNames()))
	for _, entry := range base {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		key := environmentKey(name)
		values[key] = value
		names[key] = name
	}
	for _, name := range patch.UnsetNames() {
		key := environmentKey(name)
		delete(values, key)
		delete(names, key)
	}
	for name, value := range patch.RevealSet() {
		key := environmentKey(name)
		values[key] = value
		names[key] = name
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, names[key]+"="+values[key])
	}
	return result
}

// applyProjectionEnvironment 在 Strategy 环境之后叠加账号投影结果。
//
// 投影是唯一允许改写 CODEX_HOME / HOME 等共享状态根的位置：Strategy 的环境补丁
// 仍受 preservesSharedNativeState 约束，账号沙箱路径只能来自投影执行器。
func applyProjectionEnvironment(
	environment []string,
	result appprojection.Result,
) ([]string, error) {
	if len(result.SetEnv) == 0 && len(result.UnsetEnv) == 0 {
		return environment, nil
	}
	patch, err := providerlaunch.NewEnvironmentPatch(result.SetEnv, result.UnsetEnv)
	if err != nil {
		return nil, err
	}
	return applyEnvironment(environment, patch), nil
}

// claudeConfigDirEnv 是 Claude Code 的配置根变量：它决定 CLI 读
// <root>/.claude.json 而不是 $HOME/.claude.json，onboarding、凭据和账号状态都跟着它走。
const claudeConfigDirEnv = "CLAUDE_CONFIG_DIR"

// applyProviderConfigRoot 把共享 Provider 状态根投影回官方 CLI 的配置变量。
//
// Claude 会话始终共享宿主 ~/.claude（Node 启动策略同样只指向这里）。Go 启动若不
// 显式设置，CLI 会改读从未完成 onboarding 的 $HOME/.claude.json，新版本会在首屏
// 对 api.anthropic.com 做连通性预检，第三方 Base URL 也会被 403 挡在门外。
func applyProviderConfigRoot(providerID string, hostHomeDir string, environment []string) []string {
	if strings.ToLower(strings.TrimSpace(providerID)) != "claude" {
		return environment
	}
	home := strings.TrimSpace(hostHomeDir)
	if home == "" {
		return environment
	}
	return setEnvironmentValue(environment, claudeConfigDirEnv, filepath.Join(home, providerroot.ConfigDir("claude")))
}

// codexHomeEnv 是 Codex 的配置根变量。
const codexHomeEnv = "CODEX_HOME"

// applyZcodePersonalProviderEnv 给 ZCode CLI 补个人 provider 配置文件路径。
// 投影由 Materializer 写入 <dataBase>/.zcode/v2/provider_config.json；官方 CLI
// 0.18.x 默认能按 ZCODE_DATA_BASE_DIR 找到它，旧 0.17.x Desktop bundle 需要显式
// ZCODE_PERSONAL_PROVIDER_CONFIG_FILE，存在时统一补齐。
func applyZcodePersonalProviderEnv(providerID string, environment []string) []string {
	if !strings.EqualFold(strings.TrimSpace(providerID), "zcode") {
		return environment
	}
	if explicit, _ := environmentValue(environment, "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE"); strings.TrimSpace(explicit) != "" {
		return environment
	}
	base, _ := environmentValue(environment, "ZCODE_DATA_BASE_DIR")
	if strings.TrimSpace(base) == "" {
		base, _ = environmentValue(environment, "HOME")
	}
	if strings.TrimSpace(base) == "" {
		return environment
	}
	configPath := filepath.Join(base, ".zcode", "v2", "provider_config.json")
	if info, err := os.Stat(configPath); err != nil || info.IsDir() {
		return environment
	}
	return setEnvironmentValue(environment, "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE", configPath)
}

// applySharedCodexConfigRoot 让 Gateway 启动共享用户真正的宿主 CODEX_HOME。
//
// 投影 HOME 只服务被投影的 Provider 账号；用户默认模型、effort、历史与信任
// 都属于宿主。显式 CODEX_HOME 永远优先；账号级投影在 Native Direct 路径
// 自行设置 CODEX_HOME，不经过本函数。
func applySharedCodexConfigRoot(providerID, codexHomeDir string, environment []string) []string {
	if !strings.EqualFold(strings.TrimSpace(providerID), "codex") {
		return environment
	}
	target := strings.TrimSpace(codexHomeDir)
	if target == "" {
		return environment
	}
	if explicit, _ := environmentValue(environment, codexHomeEnv); strings.TrimSpace(explicit) != "" {
		return environment
	}
	return setEnvironmentValue(environment, codexHomeEnv, target)
}

// applyGatewayCollabEnv 给每次 Provider 启动注入本机网关地址与客户端密钥，
// 供 aih-collab skill 与 CodeBuddy 图片粘贴 hook 使用（与旧 Node
// buildGatewayCollabEnv 同口径：读 config:server，读取失败不阻塞启动）。
func (runner *Runner) applyGatewayCollabEnv(environment []string) []string {
	if runner == nil || strings.TrimSpace(runner.aiHomeDir) == "" {
		return environment
	}
	store, err := appstate.OpenServerConfigStore(runner.aiHomeDir)
	if err != nil {
		return environment
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, found, err := store.ReadServerConfig(ctx)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return environment
	}
	var input map[string]any
	if json.Unmarshal([]byte(raw), &input) != nil {
		return environment
	}
	values := serverconfig.Sanitize(input)
	host := serverconfig.DefaultHost
	if value, ok := values["host"].(string); ok && strings.TrimSpace(value) != "" {
		host = serverconfig.NormalizeLoopbackHost(value)
	}
	port := serverconfig.NormalizePort(values["port"])
	apiKey, _ := values["apiKey"].(string)
	if strings.TrimSpace(apiKey) == "" {
		apiKey = "dummy"
	}
	patch, err := providerlaunch.NewEnvironmentPatch(map[string]string{
		"AIH_GATEWAY_BASE_URL": serverconfig.BaseURL(host, port, ""),
		"AIH_GATEWAY_API_KEY":  strings.TrimSpace(apiKey),
	}, nil)
	if err != nil {
		return environment
	}
	return applyEnvironment(environment, patch)
}

// applyProviderClipboardEnv 防止 CodeBuddy 家族在 tmux 内读取图片前调用
// `tmux save-buffer - | pbcopy` 覆盖系统剪贴板图片。aih 默认把交互式 Provider
// 放进 tmux 持久会话；子进程隐藏 TMUX 后仍运行在 tmux 中，但会走系统剪贴板读取。
func applyProviderClipboardEnv(providerID string, environment []string) []string {
	if !isCodeBuddyFamilyProvider(providerID) {
		return environment
	}
	return unsetEnvironmentValue(environment, "TMUX")
}

// setEnvironmentValue 覆盖 Runtime 动态分配的 Socket 等非持久配置。
func setEnvironmentValue(environment []string, name string, value string) []string {
	patch, _ := providerlaunch.NewEnvironmentPatch(map[string]string{name: value}, nil)
	return applyEnvironment(environment, patch)
}

// applyAccountRefEnvironment 写入本次账号的进程标记：WebUI 运行态与宿主进程扫描
// 靠 AIH_PROVIDER_ACCOUNT_REF 把 CLI 归到账号，宿主继承值必须先被替换掉。
func applyAccountRefEnvironment(
	environment []string,
	accountRef accountcore.AccountRef,
) []string {
	if ref := accountRef.String(); ref != "" {
		return setEnvironmentValue(environment, providerruntime.ProviderAccountRefEnv, ref)
	}
	return unsetEnvironmentValue(environment, providerruntime.ProviderAccountRefEnv)
}

// unsetEnvironmentValue 删除 Runtime 已经转移到本地代理内存的敏感变量。
func unsetEnvironmentValue(environment []string, name string) []string {
	patch, _ := providerlaunch.NewEnvironmentPatch(nil, []string{name})
	return applyEnvironment(environment, patch)
}

// environmentValue 按当前平台的环境变量大小写规则读取最终值。
func environmentValue(environment []string, name string) (string, bool) {
	target := environmentKey(name)
	for _, entry := range environment {
		entryName, value, found := strings.Cut(entry, "=")
		if found && environmentKey(entryName) == target {
			return value, true
		}
	}
	return "", false
}

// environmentKey 在 Windows 上按环境变量不区分大小写的规则去重。
func environmentKey(name string) string {
	return environmentKeyForOS(runtime.GOOS, name)
}

// environmentKeyForOS 隔离平台规则，避免测试依赖实际运行主机。
func environmentKeyForOS(goos string, name string) string {
	if goos == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

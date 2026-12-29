package webuiopenappapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/hostapps"
	"github.com/madou1217/ai_home/internal/adapters/kimi/desktopsession"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
	"github.com/madou1217/ai_home/internal/runtime/sharedcache"
	"github.com/madou1217/ai_home/internal/runtime/storagepolicy"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

const (
	defaultOpenAIBaseURL = codex.DefaultAPIBaseURL

	kimiTokenOrigin     = "https://www.kimi.com"
	kimiEncryptionTag   = "safeStorage.v1"
	kimiMinEncStoreSize = 128

	claudeGatewayProfile3p = "Claude-3p"
	codebuddyIdeExtID      = "ai-home.aih-native-session-bridge"
)

var (
	uuidV4Pattern      = regexp.MustCompile(`^[a-f0-9-]{36}$`)
	codebuddyUIDRegexp = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	codebuddyDotRegexp = regexp.MustCompile(`^\.[A-Za-z0-9_-]+$`)
)

type desktopPrepContext struct {
	ctx                  context.Context
	deps                 NativeLauncherDependencies
	req                  Request
	snapshot             AccountSnapshot
	catalogDef           providers.Definition
	hasCatalogDef        bool
	profileDir           string
	userDataDir          string
	applicationName      string
	hostHomeDir          string
	aiHomeDir            string
	repoRoot             string
	platformKey          string // "darwin" | "windows" | "linux"
	egress               EgressResolution
	egressPrepared       bool
	rollback             *fileRollback
	envMap               map[string]envEntry
	extraArgs            []string
	requiresRestart      bool
	reuseRunningInstance bool
	restartFailedError   string
	resolved             DesktopAppRecord
	baseEnv              []string
}

func newDesktopPrepContext(
	ctx context.Context,
	deps NativeLauncherDependencies,
	req Request,
	snapshot AccountSnapshot,
	profileDir string,
	userDataDir string,
	applicationName string,
	hostHomeDir string,
	platformKey string,
	baseEnv []string,
) *desktopPrepContext {
	reuseRunning := true
	restartFailedErr := "desktop_restart_failed"
	if strings.EqualFold(req.Provider, "kimi") {
		reuseRunning = false
		restartFailedErr = "kimi_desktop_restart_failed"
	}
	var def providers.Definition
	var hasDef bool
	if deps.Catalog != nil {
		def, hasDef = deps.Catalog.Get(req.Provider)
	}
	return &desktopPrepContext{
		ctx:                  ctx,
		deps:                 deps,
		req:                  req,
		snapshot:             snapshot,
		catalogDef:           def,
		hasCatalogDef:        hasDef,
		profileDir:           profileDir,
		userDataDir:          userDataDir,
		applicationName:      applicationName,
		hostHomeDir:          hostHomeDir,
		aiHomeDir:            deps.AIHomeDir,
		repoRoot:             deps.RepoRoot,
		platformKey:          platformKey,
		rollback:             newFileRollback(),
		envMap:               envSliceToMap(baseEnv),
		reuseRunningInstance: reuseRunning,
		restartFailedError:   restartFailedErr,
		baseEnv:              baseEnv,
	}
}

func (p *desktopPrepContext) setEnv(key, value string) {
	if p == nil || strings.TrimSpace(key) == "" {
		return
	}
	setEnvKey(p.envMap, key, value)
}

func (p *desktopPrepContext) deleteEnv(key string) {
	if p == nil || strings.TrimSpace(key) == "" {
		return
	}
	deleteEnvKey(p.envMap, key)
}

func (p *desktopPrepContext) decorateBaseEnv() {
	if p == nil {
		return
	}
	if p.hasCatalogDef && p.catalogDef.CLI != nil && p.catalogDef.CLI.DesktopClient != nil {
		if key := strings.TrimSpace(p.catalogDef.CLI.DesktopClient.UserDataEnvKey); key != "" {
			p.setEnv(key, p.userDataDir)
		}
	}
	p.setEnv("AIH_ACCOUNT_APP", "1")
	if p.req.AccountRef != "" {
		p.setEnv("AIH_PROVIDER_ACCOUNT_REF", p.req.AccountRef)
	}
	if p.aiHomeDir != "" {
		p.setEnv("AIH_HOME_DIR", p.aiHomeDir)
	}

	providerID := strings.ToLower(strings.TrimSpace(p.req.Provider))
	if decorator, found := baseEnvDecorators[providerID]; found {
		decorator(p)
		return
	}
	// CodeBuddy 家族的成员集合由 providerstorage 的家族布局声明，避免在
	// transport 里再抄一份四个 Provider 的名单。
	if codebuddyfamilystorage.IsFamilyProvider(providerID) {
		p.decorateCodebuddyFamilyBaseEnv()
		return
	}
	p.decorateIsolatedBaseEnv()
}

// baseEnvDecorators 按 Provider 分派桌面启动的基础环境装饰。
//
// 表里没有的 Provider 走隔离默认分支（HOME/XDG 全部指向账号 profile）。
// 新增 Provider 需要专门的环境语义时，在这里登记一个装饰方法即可。
var baseEnvDecorators = map[string]func(*desktopPrepContext){
	"codex":  (*desktopPrepContext).decorateCodexBaseEnv,
	"agy":    (*desktopPrepContext).decorateAgyBaseEnv,
	"zcode":  (*desktopPrepContext).decorateZcodeBaseEnv,
	"kimi":   (*desktopPrepContext).decorateKimiBaseEnv,
	"claude": (*desktopPrepContext).decorateClaudeBaseEnv,
}

// decorateKimiBaseEnv：Kimi 桌面端共享宿主 HOME，但配置根固定在账号 profile。
func (p *desktopPrepContext) decorateKimiBaseEnv() {
	p.setEnv("KIMI_CODE_HOME", filepath.Join(p.profileDir, providerroot.ConfigDir("kimi")))
	if p.hostHomeDir != "" {
		p.setEnv("HOME", p.hostHomeDir)
		p.setEnv("USERPROFILE", p.hostHomeDir)
		p.applySharedCacheEnv()
		p.applyProviderXdgEnv()
	}
}

// decorateClaudeBaseEnv：Claude 桌面端配置根跟随宿主 HOME，进程 HOME 仍隔离。
func (p *desktopPrepContext) decorateClaudeBaseEnv() {
	configRoot := p.hostHomeDir
	if configRoot == "" {
		configRoot = p.profileDir
	}
	p.setEnv("CLAUDE_CONFIG_DIR", filepath.Join(configRoot, providerroot.ConfigDir("claude")))
	p.setEnv("HOME", p.profileDir)
	p.setEnv("USERPROFILE", p.profileDir)
	p.applySharedCacheEnv()
	p.applyProviderXdgEnv()
}

// decorateIsolatedBaseEnv 是通用 Electron 应用的默认隔离：HOME 与 XDG 配置/数据/
// 状态都指向 profile（未确认这些目录是否有登录态），只共享缓存与工具链。
func (p *desktopPrepContext) decorateIsolatedBaseEnv() {
	p.setEnv("HOME", p.profileDir)
	p.setEnv("USERPROFILE", p.profileDir)
	p.setEnv("XDG_CONFIG_HOME", p.profileDir)
	p.setEnv("XDG_DATA_HOME", filepath.Join(p.profileDir, ".local", "share"))
	p.setEnv("XDG_STATE_HOME", filepath.Join(p.profileDir, ".local", "state"))
	if p.platformKey == "windows" {
		// Electron/VS Code 在 Windows 读 %APPDATA%/%LOCALAPPDATA%；实测把这两个
		// 变量指向账号目录后，appData 落进账号 profile 且宿主目录不再被写
		// （Qoder 探针：probe\Qoder 生成、宿主 %APPDATA%\Qoder 时间戳不变）。
		// 不重定向时 Qoder 的 machine_token、OpenCode 的 Login Data 会写进宿主。
		p.setEnv("APPDATA", filepath.Join(p.profileDir, "AppData", "Roaming"))
		p.setEnv("LOCALAPPDATA", filepath.Join(p.profileDir, "AppData", "Local"))
	}
	p.applySharedCacheEnv()
	// 审计表里登记了部分/全部可共享根的 Provider（当前是 opencode）在这里覆盖；
	// 未登记者（qoder/qodercn 等）保持上面的账号私有路径。
	p.applyProviderXdgEnv()
}

func (p *desktopPrepContext) applySharedCacheEnv() {
	if strings.TrimSpace(p.hostHomeDir) == "" {
		return
	}
	// 缓存与工具链变量永远共享；XDG_CONFIG/DATA/STATE 可能承载某些客户端的
	// 登录态，按 desktopXDGShares 的审计结论逐根决定（applyProviderXdgEnv）。
	p.setEnv("XDG_CACHE_HOME", filepath.Join(p.hostHomeDir, ".cache"))
	for key, value := range sharedcache.Env(p.hostHomeDir, runtime.GOOS) {
		p.setEnv(key, value)
	}
}

// desktopXDGShare 是桌面进程 XDG 三根的宿主共享审计结果：true 表示该根以宿主为
// 准，false 表示账号私有（留在账号投影目录里）。
type desktopXDGShare struct {
	Config bool
	Data   bool
	State  bool
}

var (
	desktopXDGAllShared = desktopXDGShare{Config: true, Data: true, State: true}
	desktopXDGIsolated  = desktopXDGShare{}
)

// desktopXDGShares 是逐 Provider 的 XDG 审计结论（2026-11-26 实测宿主目录与
// Windows %APPDATA%/%LOCALAPPDATA%）。表外的 Provider 一律隔离：新增 Provider
// 必须审计后显式登记，不能靠“默认共享”蒙过去。
//
//   - codex / claude / zcode / kimi / CodeBuddy 家族：凭据在各自配置根或账号 auth
//     artifact 里，XDG 三根没有登录态 → 全部共享。
//   - opencode：auth.json 在 XDG_DATA_HOME（宿主与账号 profile 各一份），data 必须
//     账号私有；config（opencode.json/插件）与 state 无凭据，CLI 投影本来就把它们
//     指向宿主 → 只共享 config/state。
//   - qoder / qodercn：登录态在 ~/.qoder/.auth；Windows 的 %APPDATA%\Qoder 里还有
//     SharedClientCache/machine_token.json 与 Network/Cookies → 三根全部账号私有。
//   - kiro（Electron/VS Code 形态）：凭据在 ~/.local/share/kiro-cli 与系统钥匙串，
//     userData 的 globalStorage/Network 也可能持有会话 → 保持隔离；darwin 原生 GUI
//     由 decorateKiroNativeEnv 单独共享（那里凭据同样在 KIRO_HOME/钥匙串）。
var desktopXDGShares = map[string]desktopXDGShare{
	"codex":    desktopXDGAllShared,
	"claude":   desktopXDGAllShared,
	"zcode":    desktopXDGAllShared,
	"kimi":     desktopXDGAllShared,
	"opencode": {Config: true, State: true},
}

func providerXDGShare(providerID string) desktopXDGShare {
	id := strings.ToLower(strings.TrimSpace(providerID))
	if share, ok := desktopXDGShares[id]; ok {
		return share
	}
	if codebuddyfamilystorage.IsFamilyProvider(id) {
		return desktopXDGAllShared
	}
	return desktopXDGIsolated
}

// applyProviderXdgEnv 按审计表把可以由宿主承载的 XDG 根指向宿主；未登记或只共享
// 部分根的 Provider 保留调用方设置的账号私有路径。
func (p *desktopPrepContext) applyProviderXdgEnv() {
	p.applyHostXdgEnv(providerXDGShare(p.req.Provider))
}

func (p *desktopPrepContext) applyHostXdgEnv(share desktopXDGShare) {
	if strings.TrimSpace(p.hostHomeDir) == "" {
		return
	}
	if share.Config {
		p.setEnv("XDG_CONFIG_HOME", filepath.Join(p.hostHomeDir, ".config"))
	}
	if share.Data {
		p.setEnv("XDG_DATA_HOME", filepath.Join(p.hostHomeDir, ".local", "share"))
	}
	if share.State {
		p.setEnv("XDG_STATE_HOME", filepath.Join(p.hostHomeDir, ".local", "state"))
	}
}

func (p *desktopPrepContext) decorateCodexBaseEnv() {
	if p.aiHomeDir != "" {
		for k, v := range codexhooks.ReadDesktopLaunchEnv(p.aiHomeDir) {
			p.setEnv(k, v)
		}
	}
	p.setEnv("CODEX_ELECTRON_USER_DATA_PATH", p.userDataDir)
	if _, _, isAPIKey := extractCodexAPIKey(p.snapshot); isAPIKey {
		p.setEnv("CODEX_HOME", filepath.Join(p.profileDir, providerroot.ConfigDir("codex")))
		p.applySharedCacheEnv()
		p.applyProviderXdgEnv()
	} else {
		p.setEnv("HOME", p.profileDir)
		p.setEnv("USERPROFILE", p.profileDir)
		p.setEnv("CODEX_HOME", filepath.Join(p.profileDir, providerroot.ConfigDir("codex")))
		if p.hostHomeDir != "" {
			p.setEnv("CODEX_SQLITE_HOME", filepath.Join(p.hostHomeDir, providerroot.ConfigDir("codex")))
		}
		p.applySharedCacheEnv()
		p.applyProviderXdgEnv()
	}
}

func (p *desktopPrepContext) decorateAgyBaseEnv() {
	p.setEnv("HOME", p.profileDir)
	p.setEnv("USERPROFILE", p.profileDir)
	p.applySharedCacheEnv()

	runtimeHome := ""
	if p.hostHomeDir != "" {
		runtimeHome = storagepolicy.ResolveRuntimeHomeRoot(p.hostHomeDir, "agy")
	}
	if runtimeHome == "" {
		runtimeHome = filepath.Join(p.profileDir, ".agy-runtime")
	}
	p.setEnv("XDG_CONFIG_HOME", filepath.Join(runtimeHome, "xdg", "config"))
	p.setEnv("XDG_DATA_HOME", filepath.Join(runtimeHome, "xdg", "data"))
	p.setEnv("XDG_STATE_HOME", filepath.Join(runtimeHome, "xdg", "state"))
	p.setEnv("XDG_CACHE_HOME", filepath.Join(runtimeHome, "xdg", "cache"))
	p.setEnv("GEMINI_CLI_SYSTEM_SETTINGS_PATH", filepath.Join(runtimeHome, providerroot.ConfigDir("gemini"), "settings.json"))
	if p.platformKey == "windows" {
		p.setEnv("APPDATA", filepath.Join(runtimeHome, "AppData", "Roaming"))
		p.setEnv("LOCALAPPDATA", filepath.Join(runtimeHome, "AppData", "Local"))
	}

	// 强制 AGY 使用文件凭据投影而非共享 macOS Keychain。
	p.setEnv("SSH_CONNECTION", "127.0.0.1 12345 127.0.0.1 22")
	p.setEnv("SSH_CLIENT", "127.0.0.1 12345 22")
	p.setEnv("SSH_TTY", "/dev/tty")
	p.setEnv("container", "docker")
	p.setEnv("WSL_DISTRO_NAME", "Ubuntu")
}

func (p *desktopPrepContext) decorateZcodeBaseEnv() {
	p.setEnv("ZCODE_DATA_BASE_DIR", p.profileDir)
	p.setEnv("ZCODE_HOME", filepath.Join(p.profileDir, providerroot.ConfigDir("zcode")))
	p.setEnv("ZCODE_CREDENTIAL_SECRET", resolveZcodeSecretForHost(p.hostHomeDir, p.baseEnv))
	// 只改 HOME；Windows 上改 USERPROFILE 会导致 ZCode 主进程静默卡死。
	p.setEnv("HOME", p.profileDir)
	p.applySharedCacheEnv()
	p.applyProviderXdgEnv()
	if p.applicationName != "" {
		p.setEnv(zcodeDesktopApplicationNameEnv, p.applicationName)
	}
}

func (p *desktopPrepContext) decorateCodebuddyFamilyBaseEnv() {
	p.setEnv("HOME", p.profileDir)
	p.setEnv("USERPROFILE", p.profileDir)
	p.applySharedCacheEnv()
	p.applyProviderXdgEnv()

	provider := strings.ToLower(strings.TrimSpace(p.req.Provider))
	dirName, ok := codebuddyfamilystorage.ConfigDir(provider)
	if !ok {
		dirName = providerroot.ConfigDir("codebuddy")
	}
	configDir := filepath.Join(p.profileDir, dirName)
	p.setEnv("CODEBUDDY_CONFIG_DIR", configDir)
	if strings.HasPrefix(provider, "workbuddy") {
		p.setEnv("WORKBUDDY_CONFIG_DIR", configDir)
	}

	p.deleteEnv("CODEBUDDY_API_KEY")
	p.deleteEnv("CODEBUDDY_BASE_URL")
	p.deleteEnv("CODEBUDDY_AUTH_TOKEN")
	if region := resolveCodebuddyInternetEnvironment(provider, p.snapshot); region != "" {
		p.setEnv("CODEBUDDY_INTERNET_ENVIRONMENT", region)
		p.setEnv("CODEBUDDY_COPILOT_INTERNET_ENVIRONMENT", region)
	}
}

func (p *desktopPrepContext) prepareSession() *Result {
	hook := desktopProviderHook(p.req.Provider)
	if hook.prepareSession == nil {
		return nil
	}
	return hook.prepareSession(p)
}

func (p *desktopPrepContext) prepareProfile() *Result {
	hook := desktopProviderHook(p.req.Provider)
	if hook.prepareProfile == nil {
		return nil
	}
	return hook.prepareProfile(p)
}

// prepareZcodeProfile 修复投影链接，并在 darwin 上写入原生代理设置。
func (p *desktopPrepContext) prepareZcodeProfile() *Result {
	repairZcodeProjectionLinks(p.profileDir)
	if p.platformKey != "darwin" || !p.egressPrepared {
		return nil
	}
	errCode, err := applyZcodeNativeProxySettings(p.profileDir, p.egress, p.rollback)
	if errCode == "" {
		return nil
	}
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	return &Result{
		OK:      false,
		Error:   errCode,
		Reason:  reason,
		Message: launchErrorMessage(errCode),
	}
}

func (p *desktopPrepContext) prepareResolvedLaunch() *Result {
	hook := desktopProviderHook(p.req.Provider)
	if hook.prepareResolvedLaunch == nil {
		return nil
	}
	return hook.prepareResolvedLaunch(p)
}

// prepareZcodeResolvedLaunch 修复投影运行时/数据/凭据布局，并在 darwin 上准备影子 App。
func (p *desktopPrepContext) prepareZcodeResolvedLaunch() *Result {
	// 先把悬空的投影链接修成本地路径，再改凭据；否则 host 的
	// storage preparation 会因 tasks-index.sqlite 或 agent launcher
	// 缺失而启动失败。
	repairZcodeProjectionRuntimeLayout(p.profileDir)
	repairZcodeProjectionDataLayout(p.profileDir)
	repairZcodeProjectionCredentialProfile(p.profileDir, p.hostHomeDir, p.baseEnv)
	if p.platformKey != "darwin" {
		return nil
	}
	shadowBundle, shadowExec, errCode, err := prepareZcodeShadowApp(
		p.ctx,
		p.aiHomeDir,
		p.repoRoot,
		p.resolved.BundlePath,
		p.resolved.ExecutablePath,
		p.deps.Runner,
	)
	if errCode != "" {
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		return &Result{
			OK:      false,
			Error:   errCode,
			Reason:  reason,
			Message: launchErrorMessage(errCode),
		}
	}
	if shadowBundle != "" {
		p.resolved.BundlePath = shadowBundle
	}
	if shadowExec != "" {
		p.resolved.ExecutablePath = shadowExec
	}
	p.decorateZcodeResolvedEnv()
	return nil
}

// prepareCodebuddyResolvedLaunch 挂载 IDE 扩展桥接目录。
func (p *desktopPrepContext) prepareCodebuddyResolvedLaunch() *Result {
	extDir, errCode, err := p.prepareCodebuddyIdeBridge()
	if errCode != "" {
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		return &Result{
			OK:      false,
			Error:   errCode,
			Reason:  reason,
			Message: launchErrorMessage(errCode),
		}
	}
	if extDir != "" {
		p.extraArgs = append(p.extraArgs, "--extensions-dir="+extDir)
	}
	return nil
}

// prepareKiroResolvedLaunch 只对旧版原生 GUI（kiro_cli_desktop）准备独立运行时 HOME。
func (p *desktopPrepContext) prepareKiroResolvedLaunch() *Result {
	if !p.isKiroNativeGUI() {
		return nil
	}
	if err := prepareKiroRuntimeHome(p.profileDir, p.hostHomeDir, p.platformKey); err != nil {
		return &Result{
			OK:      false,
			Error:   "kiro_desktop_profile_unavailable",
			Reason:  err.Error(),
			Message: launchErrorMessage("kiro_desktop_profile_unavailable"),
		}
	}
	p.decorateKiroNativeEnv()
	return nil
}

func (p *desktopPrepContext) decorateZcodeResolvedEnv() {
	if p.platformKey != "darwin" {
		return
	}
	fields := map[string]string{
		"captchaState": filepath.Join(p.profileDir, ".aih-runtime", "zcode-captcha-hook.json"),
		"scope":        p.req.AccountRef,
		"usageLog":     filepath.Join(p.profileDir, ".aih-runtime", "zcode-model-usage-owners.jsonl"),
	}
	if p.aiHomeDir != "" {
		fields["harnessStore"] = filepath.Join(p.aiHomeDir, "run", "zcode-harness-system.json")
	}
	if captureLog := resolveZcodeRequestCaptureLogPath(p.aiHomeDir); captureLog != "" {
		fields["requestLog"] = captureLog
	}
	if mailboxDir, identity := resolveZcodeBridgeDirs(p.profileDir, p.snapshot); mailboxDir != "" && identity != "" {
		fields["bridgeDir"] = mailboxDir
		fields["bridgeIdentity"] = identity
	}
	if encoded := encodeZcodeContext(fields); encoded != "" {
		p.setEnv("AIH_ZCODE_CONTEXT", encoded)
	}
	if p.resolved.BundlePath != "" && p.repoRoot != "" {
		if nodeExe := findNodeExecutable(p.baseEnv, p.platformKey); nodeExe != "" {
			if launcherPath, ok := ensureZcodeAgentLauncher(p.profileDir, nodeExe, p.repoRoot, p.resolved.BundlePath); ok {
				p.setEnv("ZCODE_AGENT_SERVER_COMMAND", launcherPath)
				p.setEnv("ZCODE_AGENT_SERVER_ARGS_JSON", `["app-server","--stdio"]`)
			}
		}
	}
}

func (p *desktopPrepContext) isKiroNativeGUI() bool {
	return p.platformKey == "darwin" && filepath.Base(strings.TrimSpace(p.resolved.ExecutablePath)) == "kiro_cli_desktop"
}

func (p *desktopPrepContext) decorateKiroNativeEnv() {
	p.setEnv("HOME", p.profileDir)
	p.setEnv("USERPROFILE", p.profileDir)
	if p.hostHomeDir != "" {
		p.setEnv("KIRO_HOME", filepath.Join(p.hostHomeDir, providerroot.ConfigDir("kiro")))
	} else {
		p.setEnv("KIRO_HOME", filepath.Join(p.profileDir, providerroot.ConfigDir("kiro")))
	}
	p.setEnv("KIRO_TEST_DB_PATH", filepath.Join(p.profileDir, "data.sqlite3"))
	p.setEnv("TMPDIR", filepath.Join(p.profileDir, "tmp")+string(filepath.Separator))
	p.applySharedCacheEnv()
	// 原生 GUI 的凭据在 KIRO_HOME（宿主）与系统钥匙串，XDG 三根可以共享；
	// Electron/VS Code 形态走 desktopXDGShares 的隔离结论。
	p.applyHostXdgEnv(desktopXDGAllShared)
	p.deleteEnv("KIRO_API_KEY")
}

func (p *desktopPrepContext) resolveSpawnPlan() SpawnSpec {
	env := applyAccountEgressProxyEnv(p.req.Provider, mapToEnvSlice(p.envMap), p.egress)
	if strings.EqualFold(p.req.Provider, "agy") && p.platformKey == "darwin" && p.resolved.BundlePath != "" {
		args := []string{"-n", "-a", p.resolved.BundlePath, "--args", "--user-data-dir=" + p.userDataDir}
		args = append(args, p.extraArgs...)
		args = decorateChromiumEgressArgs(p.req.Provider, args, p.egress)
		return SpawnSpec{
			File:        "/usr/bin/open",
			Args:        args,
			Dir:         p.profileDir,
			Env:         env,
			WindowsHide: false,
		}
	}
	if p.isKiroNativeGUI() {
		instanceName := p.applicationName
		if instanceName == "" {
			instanceName = hostapps.ApplicationName("kiro", p.req.AccountRef)
		}
		return SpawnSpec{
			File:        "/bin/bash",
			Args:        []string{"-c", `exec -a "$0" "$@"`, instanceName, p.resolved.ExecutablePath, "--allow-multiple"},
			Dir:         p.profileDir,
			Env:         env,
			WindowsHide: false,
		}
	}
	args := make([]string, 0, 1+len(p.extraArgs)+2)
	args = append(args, "--user-data-dir="+p.userDataDir)
	args = append(args, p.extraArgs...)
	args = decorateChromiumEgressArgs(p.req.Provider, args, p.egress)
	if p.platformKey == "darwin" && p.resolved.BundlePath != "" {
		// Launch via LaunchServices so the .app gets its own bundle TCC identity
		// instead of inheriting AIH's responsibility or a raw inner-binary path row.
		openArgs := append([]string{"-n", "-a", p.resolved.BundlePath, "--args"}, args...)
		return SpawnSpec{
			File:        "/usr/bin/open",
			Args:        openArgs,
			Dir:         p.profileDir,
			Env:         env,
			WindowsHide: false,
		}
	}
	return SpawnSpec{
		File:        p.resolved.ExecutablePath,
		Args:        args,
		Dir:         p.profileDir,
		Env:         env,
		WindowsHide: false,
	}
}

func (p *desktopPrepContext) beforeSpawnHook() {
	if strings.EqualFold(p.req.Provider, "codex") && p.deps.CodexHooks != nil {
		if _, err := p.deps.CodexHooks.EnsureInstalled(); err != nil {
			p.warn("codex desktop hook install failed: " + err.Error())
		}
		res := p.deps.CodexHooks.SetDesktopAccountRef(p.req.AccountRef)
		if res.OK && res.Changed {
			_ = p.deps.CodexHooks.RestartRunningAppServers()
		}
	}
}

func (p *desktopPrepContext) warn(msg string) {
	if p.deps.Warn != nil && strings.TrimSpace(msg) != "" {
		p.deps.Warn(msg)
	}
}

func afterCloseDesktopProvider(
	ctx context.Context,
	deps NativeLauncherDependencies,
	req Request,
	snapshot AccountSnapshot,
	profileDir string,
	now time.Time,
) {
	hook := desktopProviderHook(req.Provider)
	if hook.afterClose == nil {
		return
	}
	hook.afterClose(ctx, deps, req, snapshot, profileDir, now)
}

// --- Codex Desktop Profile ---

func extractCodexAPIKey(snapshot AccountSnapshot) (apiKey string, baseURL string, ok bool) {
	if snapshot.Credential != nil {
		if auth, isAPIKey := snapshot.Credential.(*codex.APIKeyAuth); isAPIKey && auth != nil {
			return strings.TrimSpace(auth.APIKey()), strings.TrimSpace(auth.BaseURL()), strings.TrimSpace(auth.APIKey()) != ""
		}
	}
	if snapshot.APIKeyMode && len(snapshot.NativeAuthJSON) > 0 {
		var root map[string]any
		if json.Unmarshal(snapshot.NativeAuthJSON, &root) == nil && root != nil {
			key := stringField(root, "OPENAI_API_KEY", "apiKey")
			urlVal := stringField(root, "OPENAI_BASE_URL", "baseUrl", "base_url")
			if envMap, okMap := root["env"].(map[string]any); okMap {
				if key == "" {
					key = stringField(envMap, "OPENAI_API_KEY")
				}
				if urlVal == "" {
					urlVal = stringField(envMap, "OPENAI_BASE_URL")
				}
			}
			if urlVal == "" {
				urlVal = strings.TrimSpace(snapshot.BaseURL)
			}
			if key != "" {
				return key, urlVal, true
			}
		}
	}
	return "", "", false
}

func (p *desktopPrepContext) prepareCodexProfile() *Result {
	apiKey, baseURL, isAPIKey := extractCodexAPIKey(p.snapshot)
	isOAuth := false
	if !isAPIKey {
		if auth, ok := p.snapshot.Credential.(*codex.OAuthAuth); ok && auth != nil {
			isOAuth = true
		}
	}
	if !isAPIKey && !isOAuth {
		return nil
	}

	mode := codexDesktopModeAPIKey
	if isOAuth {
		switch strings.ToLower(strings.TrimSpace(p.req.DesktopMode)) {
		case "native":
			mode = codexDesktopModeNative
		case "relay":
			mode = codexDesktopModeRelay
		case "":
			// OAuth 账号有两条合法走向，不能替用户猜：原生直连会直接用账号的
			// ChatGPT 授权，中转则把模型请求交给本机 AIH Server 的账号路由。
			return &Result{
				OK:     false,
				Status: "choice_required",
				Error:  "codex_desktop_mode_required",
				RequiredAction: map[string]any{
					"kind":    "codex-desktop-mode",
					"options": []string{"native", "relay"},
				},
				Message: "该 Codex 账号使用 OAuth 登录，请选择原生直连或经 AIH Server 中转。",
			}
		default:
			return &Result{
				OK:      false,
				Error:   "codex_desktop_mode_invalid",
				Message: "Codex Desktop 只支持 native 或 relay 两种连接方式。",
			}
		}
	}

	relayBaseURL := ""
	relayClientKey := ""
	if mode == codexDesktopModeRelay {
		relayBaseURL = codexRelayBaseURL(p.deps.ServerBaseURL)
		relayClientKey = p.deps.resolveClientKey()
		if relayBaseURL == "" || relayClientKey == "" {
			return &Result{
				OK:      false,
				Error:   "codex_desktop_relay_unavailable",
				Message: "本机 AIH Server 的中转地址或客户端密钥不可用，无法以中转方式打开 Codex Desktop。",
			}
		}
	}

	var hostConfig string
	if p.hostHomeDir != "" {
		if raw, err := os.ReadFile(filepath.Join(p.hostHomeDir, providerroot.ConfigDir("codex"), "config.toml")); err == nil {
			hostConfig = string(raw)
		}
	}
	sqliteHome := ""
	if p.hostHomeDir != "" {
		sqliteHome = filepath.Join(p.hostHomeDir, providerroot.ConfigDir("codex"))
	}
	if isAPIKey && strings.TrimSpace(baseURL) == "" {
		baseURL = defaultOpenAIBaseURL
	}

	// API Key 账号的模型必须来自账号自己的模型事实。宿主 config 里的 model 属于
	// 宿主账号池（AIH 网关），把它原样投给只有 qwen/deepseek 的上游会直接请求
	// 一个不存在的模型。
	model := hostRootModel(hostConfig)
	dropModelTuning := false
	if isAPIKey {
		facts := p.codexDesktopModelFacts()
		if facts.Known {
			// AIH 的账号探测已经记录了这个账号被上游 401 拒绝；此时再拉起桌面端
			// 只会让用户在 App 里看到原始错误。直接按认证失效处理，走重新配置入口。
			if facts.AuthRejected && facts.ProbeAtMS > p.snapshot.CredentialUpdatedAtMS {
				return &Result{
					OK:      false,
					Error:   "account_auth_invalid",
					Reason:  facts.ProbeMessage,
					Message: "该账号最近一次上游探测返回认证失败（401/403），请更新 API Key 或端点后重试。",
				}
			}
			if len(facts.Models) == 0 {
				return &Result{
					OK:      false,
					Error:   "codex_desktop_model_unavailable",
					Message: "该账号没有可用的模型目录（上游未发现模型或全部被停用），无法确定桌面端模型。",
				}
			}
		}
		model, dropModelTuning = selectCodexDesktopModel(facts, model)
	}

	codexHome := filepath.Join(p.profileDir, providerroot.ConfigDir("codex"))
	authPath := filepath.Join(codexHome, "auth.json")
	configPath := filepath.Join(codexHome, "config.toml")
	p.rollback.snapshot(authPath, configPath)

	if err := ensurePrivateDirectory(codexHome, "codex_desktop_profile_not_private"); err != nil {
		return &Result{
			OK:      false,
			Error:   "codex_desktop_profile_prepare_failed",
			Reason:  err.Error(),
			Message: launchErrorMessage("codex_desktop_profile_prepare_failed"),
		}
	}
	if isAPIKey {
		authDoc := map[string]any{
			"auth_mode":      "apikey",
			"OPENAI_API_KEY": apiKey,
			"tokens":         nil,
			"last_refresh":   nil,
		}
		if err := writeJSONAtomic(authPath, authDoc); err != nil {
			return &Result{
				OK:      false,
				Error:   "codex_desktop_profile_prepare_failed",
				Reason:  err.Error(),
				Message: launchErrorMessage("codex_desktop_profile_prepare_failed"),
			}
		}
	}

	var agentsMat *codexagents.MaterializedResult
	if p.aiHomeDir != "" {
		driveMode := codexagents.DriveModeOAuth
		switch mode {
		case codexDesktopModeRelay:
			driveMode = codexagents.DriveModeAIHServer
		case codexDesktopModeAPIKey:
			driveMode = codexagents.DriveModeForBaseURL(baseURL)
		}
		if mat, matErr := codexagents.ResolveAndMaterialize(p.ctx, p.aiHomeDir, p.snapshot.AccountRef.String(), driveMode); matErr == nil {
			agentsMat = &mat
		} else {
			p.warn("resolve codex agents failed: " + matErr.Error())
		}
	}

	configText := buildCodexDesktopConfig(codexDesktopConfigInput{
		HostConfig:          hostConfig,
		Mode:                mode,
		AccountRef:          p.snapshot.AccountRef.String(),
		Label:               codexAccountLabel(p.snapshot),
		AccountBaseURL:      baseURL,
		RelayBaseURL:        relayBaseURL,
		SQLiteHome:          sqliteHome,
		Model:               model,
		DropHostModelTuning: dropModelTuning,
		Agents:              agentsMat,
	})
	if err := writeBytesAtomic(configPath, []byte(configText), 0o600); err != nil {
		return &Result{
			OK:      false,
			Error:   "codex_desktop_profile_prepare_failed",
			Reason:  err.Error(),
			Message: launchErrorMessage("codex_desktop_profile_prepare_failed"),
		}
	}
	if mode == codexDesktopModeRelay {
		// 中转凭据只进进程环境，不落盘：auth.json 保留 OAuth 登录态，
		// Provider 用 env_key 读取这里的 AIH 客户端密钥。
		p.setEnv(codexRelayEnvKey, relayClientKey)
	}
	return nil
}

func codexAccountLabel(snapshot AccountSnapshot) string {
	for _, candidate := range []string{snapshot.DisplayName, snapshot.Email} {
		if label := strings.TrimSpace(candidate); label != "" {
			return label
		}
	}
	return snapshot.AccountRef.String()
}

// escapeTomlBasicString 转义 TOML 基本字符串中的反斜杠与双引号。
func escapeTomlBasicString(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`)
}

// --- Claude Desktop Gateway (Claude-3p) ---

func (p *desktopPrepContext) prepareClaudeProfile() *Result {
	env := envSliceToStringMap(p.baseEnv)
	env["AIH_ROOT"] = p.repoRoot
	if reason := apps.PrepareClaudeDesktopGateway(p.ctx, apps.Options{
		AIHomeDir:   p.aiHomeDir,
		HostHomeDir: p.hostHomeDir,
		Platform:    catalogPlatformKey(p.platformKey),
		Env:         env,
	}); reason != "" {
		return &Result{
			OK:      false,
			Error:   "claude_gateway_prepare_failed",
			Reason:  reason,
			Message: launchErrorMessage("claude_gateway_prepare_failed"),
		}
	}
	return nil
}

func resolveClaudeDesktopGatewayDir(platformKey, hostHomeDir string, baseEnv []string) string {
	home := strings.TrimSpace(hostHomeDir)
	if home == "" {
		return ""
	}
	switch platformKey {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", claudeGatewayProfile3p)
	case "windows":
		localAppData := firstEnvValue(envSliceToMap(baseEnv), "LOCALAPPDATA")
		if strings.TrimSpace(localAppData) == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(localAppData, claudeGatewayProfile3p)
	default:
		return ""
	}
}

func readServerConfigGatewayBaseURL(aiHomeDir string) string {
	port := 8080
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(aiHomeDir), "server-config.json"))
	if err == nil {
		var cfg map[string]any
		if json.Unmarshal(raw, &cfg) == nil && cfg != nil {
			if p := int64Field(cfg, "port"); p > 0 && p <= 65535 {
				port = int(p)
			}
		}
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func generateUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// --- Kimi Desktop Managed Session ---

func (p *desktopPrepContext) prepareKimiSession() *Result {
	requiredAction := map[string]any{"kind": "desktop-login", "flow": "kimi-desktop-session"}
	warnAction := map[string]any{"kind": "desktop-login", "flow": "kimi-desktop-session", "warn": true}

	var session desktopsession.Session
	var hasSession bool
	if p.deps.KimiSessions != nil {
		s, found, err := p.deps.KimiSessions.ReadSession(p.ctx, p.req.AccountRef)
		if err == nil && found {
			session = s
			hasSession = true
		}
	}
	if !hasSession && len(p.snapshot.NativeAuthJSON) > 0 {
		if s, ok := parseKimiDesktopSessionFromJSON(p.snapshot.NativeAuthJSON); ok {
			session = s
			hasSession = true
		}
	}

	if adopted := p.adoptKimiTokensFromProfile(); adopted != nil && adopted.RefreshToken != "" {
		if !hasSession || adopted.RefreshToken != session.RefreshToken {
			session.AccessToken = adopted.AccessToken
			session.RefreshToken = adopted.RefreshToken
			if adopted.UserID != "" {
				session.UserID = adopted.UserID
			}
			session.UpdatedAtMS = p.deps.nowTime().UnixMilli()
			hasSession = true
			if p.deps.KimiSessions != nil {
				_ = p.deps.KimiSessions.WriteSession(p.ctx, p.req.AccountRef, session)
			}
		}
	}

	hasExistingStore := hasKimiDesktopTokenStore(p.userDataDir)
	if hasExistingStore && (hasSession && session.RefreshToken != "" && p.platformKey == "darwin" || p.platformKey == "darwin" && hasExistingStore) {
		return nil
	}
	if hasExistingStore && p.platformKey == "windows" {
		return nil
	}
	if !hasSession || (strings.TrimSpace(session.AccessToken) == "" && strings.TrimSpace(session.RefreshToken) == "") {
		if hasExistingStore {
			return nil
		}
		return &Result{
			OK:             false,
			Error:          "kimi_desktop_session_required",
			Message:        launchErrorMessage("kimi_desktop_session_required"),
			RequiredAction: requiredAction,
		}
	}

	if err := p.seedKimiDesktopTokenStore(session); err != nil {
		if hasExistingStore {
			return nil
		}
		return &Result{
			OK:             false,
			Error:          "kimi_desktop_session_seed_failed",
			Reason:         err.Error(),
			Message:        launchErrorMessage("kimi_desktop_session_seed_failed"),
			RequiredAction: warnAction,
		}
	}
	p.requiresRestart = true
	return nil
}

func parseKimiDesktopSessionFromJSON(raw json.RawMessage) (desktopsession.Session, bool) {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil || root == nil {
		return desktopsession.Session{}, false
	}
	ds, ok := root["desktopSession"].(map[string]any)
	if !ok || ds == nil {
		return desktopsession.Session{}, false
	}
	access := stringField(ds, "accessToken", "access_token")
	refresh := stringField(ds, "refreshToken", "refresh_token")
	userID := stringField(ds, "userId", "user_id")
	if access == "" && refresh == "" {
		return desktopsession.Session{}, false
	}
	return desktopsession.Session{
		AccessToken:  access,
		RefreshToken: refresh,
		UserID:       userID,
		UpdatedAtMS:  int64Field(ds, "updatedAtMs", "updated_at_ms"),
	}, true
}

func (p *desktopPrepContext) adoptKimiTokensFromProfile() *desktopsession.Session {
	if p.platformKey != "darwin" && p.platformKey != "windows" {
		return nil
	}
	storePath := filepath.Join(p.userDataDir, "bridge-store", "token-store.json")
	raw, err := os.ReadFile(storePath)
	if err != nil {
		return nil
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil
	}
	if stringField(obj, "encryption") != kimiEncryptionTag {
		return parseKimiTokenStorePlaintext(raw)
	}
	if p.platformKey != "windows" {
		return nil
	}
	encData := stringField(obj, "data")
	if encData == "" {
		return nil
	}
	rawBlob, err := base64.StdEncoding.DecodeString(encData)
	if err != nil {
		return nil
	}
	aesKey := p.ensureKimiProfileAESKey()
	if len(aesKey) != 32 {
		return nil
	}
	plain := decryptChromiumV10(aesKey, rawBlob)
	if plain == "" {
		return nil
	}
	return parseKimiTokenStorePlaintext([]byte(plain))
}

func parseKimiTokenStorePlaintext(raw []byte) *desktopsession.Session {
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil
	}
	tokens, ok := obj["tokens"].(map[string]any)
	if !ok || tokens == nil {
		return nil
	}
	access := stringField(tokens, "access_token")
	refresh := stringField(tokens, "refresh_token")
	if access == "" && refresh == "" {
		return nil
	}
	return &desktopsession.Session{
		AccessToken:  access,
		RefreshToken: refresh,
		UserID:       stringField(tokens, "msh_user_id"),
	}
}

func hasKimiDesktopTokenStore(userDataDir string) bool {
	storePath := filepath.Join(userDataDir, "bridge-store", "token-store.json")
	raw, err := os.ReadFile(storePath)
	if err != nil {
		return false
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return false
	}
	if stringField(obj, "encryption") == kimiEncryptionTag {
		data := stringField(obj, "data")
		if data == "" {
			return false
		}
		decoded, decErr := base64.StdEncoding.DecodeString(data)
		return decErr == nil && len(decoded) >= kimiMinEncStoreSize
	}
	return parseKimiTokenStorePlaintext(raw) != nil
}

func (p *desktopPrepContext) seedKimiDesktopTokenStore(session desktopsession.Session) error {
	if strings.TrimSpace(session.AccessToken) == "" || strings.TrimSpace(session.RefreshToken) == "" {
		return errors.New("missing_params")
	}
	payloadObj := map[string]any{
		"origin": kimiTokenOrigin,
		"tokens": map[string]any{
			"refresh_token": session.RefreshToken,
			"access_token":  session.AccessToken,
			"msh_user_id":   session.UserID,
		},
	}
	payloadBytes, err := json.Marshal(payloadObj)
	if err != nil {
		return err
	}
	storePath := filepath.Join(p.userDataDir, "bridge-store", "token-store.json")
	switch p.platformKey {
	case "darwin":
		if err := writeBytesAtomic(storePath, payloadBytes, 0o600); err != nil {
			return err
		}
	case "windows":
		aesKey := p.ensureKimiProfileAESKey()
		if len(aesKey) != 32 {
			return errors.New("profile_key_unavailable")
		}
		encrypted, encErr := encryptChromiumV10(aesKey, payloadBytes)
		if encErr != nil {
			return encErr
		}
		wrapper := map[string]any{
			"encryption": kimiEncryptionTag,
			"data":       base64.StdEncoding.EncodeToString(encrypted),
		}
		if err := writeJSONAtomic(storePath, wrapper); err != nil {
			return err
		}
	default:
		return errors.New("unsupported_platform")
	}
	regionPath := filepath.Join(p.userDataDir, "bridge-store", "region.json")
	return writeJSONAtomic(regionPath, map[string]any{"lastEffective": "china"})
}

func (p *desktopPrepContext) ensureKimiProfileAESKey() []byte {
	localStatePath := filepath.Join(p.userDataDir, "Local State")
	localState := map[string]any{}
	if raw, err := os.ReadFile(localStatePath); err == nil {
		_ = json.Unmarshal(raw, &localState)
	}
	if osCrypt, ok := localState["os_crypt"].(map[string]any); ok && osCrypt != nil {
		if existing := stringField(osCrypt, "encrypted_key"); existing != "" {
			if out := p.dpapiUnprotectBase64(existing); len(out) == 32 {
				return out
			}
			return nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	protected := p.dpapiProtectBase64(base64.StdEncoding.EncodeToString(key))
	if protected == "" {
		return nil
	}
	protBytes, err := base64.StdEncoding.DecodeString(protected)
	if err != nil {
		return nil
	}
	wrapped := append([]byte("DPAPI"), protBytes...)
	osCrypt, _ := localState["os_crypt"].(map[string]any)
	if osCrypt == nil {
		osCrypt = map[string]any{}
	}
	osCrypt["encrypted_key"] = base64.StdEncoding.EncodeToString(wrapped)
	localState["os_crypt"] = osCrypt
	if err := writeJSONAtomic(localStatePath, localState); err != nil {
		return nil
	}
	return key
}

func (p *desktopPrepContext) dpapiProtectBase64(plainBase64 string) string {
	script := `$plain=[Convert]::FromBase64String($env:AIH_DPAPI_PLAIN);$blob=[System.Security.Cryptography.ProtectedData]::Protect($plain,$null,[System.Security.Cryptography.DataProtectionScope]::CurrentUser);[Console]::Out.Write([Convert]::ToBase64String($blob))`
	ps := `Add-Type -AssemblyName System.Security;` + script
	env := append(append([]string(nil), p.baseEnv...), "AIH_DPAPI_PLAIN="+plainBase64)
	out := p.deps.Runner.Run(p.ctx, "powershell", []string{"-NoProfile", "-Command", ps}, RunOptions{Env: env, Timeout: 15 * time.Second})
	if out.Err != nil || out.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(out.Stdout)
}

func (p *desktopPrepContext) dpapiUnprotectBase64(blobBase64 string) []byte {
	script := `$blob=[Convert]::FromBase64String($env:AIH_DPAPI_BLOB);if ($blob.Length -gt 5 -and [Text.Encoding]::ASCII.GetString($blob[0..4]) -eq DPAPI) { $blob = $blob[5..($blob.Length-1)] };$plain=[System.Security.Cryptography.ProtectedData]::Unprotect($blob,$null,[System.Security.Cryptography.DataProtectionScope]::CurrentUser);[Console]::Out.Write([Convert]::ToBase64String($plain))`
	ps := `Add-Type -AssemblyName System.Security;` + script
	env := append(append([]string(nil), p.baseEnv...), "AIH_DPAPI_BLOB="+blobBase64)
	out := p.deps.Runner.Run(p.ctx, "powershell", []string{"-NoProfile", "-Command", ps}, RunOptions{Env: env, Timeout: 15 * time.Second})
	if out.Err != nil || out.ExitCode != 0 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out.Stdout))
	if err != nil {
		return nil
	}
	return raw
}

func encryptChromiumV10(aesKey, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	out := make([]byte, 0, 3+len(nonce)+len(sealed))
	out = append(out, "v10"...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func decryptChromiumV10(aesKey, raw []byte) string {
	if len(raw) < 3+12+16 || string(raw[:3]) != "v10" {
		return ""
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	plain, err := gcm.Open(nil, raw[3:15], raw[15:], nil)
	if err != nil {
		return ""
	}
	return string(plain)
}

// --- CodeBuddy Family Keychain / Bridge / Shared Data Roots ---

// codebuddyRegionBySite 是国内站桌面端的默认站点环境。
var codebuddyRegionBySite = map[string]string{
	"codebuddycn": "internal",
	"workbuddycn": "internal",
}

func resolveCodebuddyInternetEnvironment(provider string, snapshot AccountSnapshot) string {
	if len(snapshot.NativeAuthJSON) > 0 {
		var root map[string]any
		if json.Unmarshal(snapshot.NativeAuthJSON, &root) == nil && root != nil {
			if envMap, ok := root["env"].(map[string]any); ok {
				if region := stringField(envMap, "CODEBUDDY_INTERNET_ENVIRONMENT"); region != "" {
					return region
				}
			}
			if region := stringField(root, "internetEnvironment", "CODEBUDDY_INTERNET_ENVIRONMENT"); region != "" {
				return region
			}
		}
	}
	return codebuddyRegionBySite[normalizeDesktopProvider(provider)]
}

func (p *desktopPrepContext) prepareCodebuddyKeychain() *Result {
	if p.platformKey != "darwin" {
		return nil
	}
	if p.profileDir == "" || filepath.Clean(p.profileDir) == filepath.Clean(p.hostHomeDir) {
		return &Result{
			OK:      false,
			Error:   "codebuddy_desktop_keychain_unavailable",
			Reason:  "desktop_home_not_isolated",
			Message: launchErrorMessage("codebuddy_desktop_keychain_unavailable"),
		}
	}
	profileEnv := overrideEnvHome(p.baseEnv, p.profileDir)
	if p.readMacDefaultKeychain(profileEnv) != "" {
		return nil
	}
	hostEnv := overrideEnvHome(p.baseEnv, p.hostHomeDir)
	hostKeychain := p.readMacDefaultKeychain(hostEnv)
	if hostKeychain == "" {
		return &Result{
			OK:      false,
			Error:   "codebuddy_desktop_keychain_unavailable",
			Reason:  "host_default_keychain_missing",
			Message: launchErrorMessage("codebuddy_desktop_keychain_unavailable"),
		}
	}
	for _, dir := range []string{
		p.profileDir,
		filepath.Join(p.profileDir, "Library"),
		filepath.Join(p.profileDir, "Library", "Preferences"),
	} {
		if err := ensurePrivateDirectory(dir, "desktop_preferences_not_private"); err != nil {
			return &Result{
				OK:      false,
				Error:   "codebuddy_desktop_keychain_unavailable",
				Reason:  err.Error(),
				Message: launchErrorMessage("codebuddy_desktop_keychain_unavailable"),
			}
		}
	}
	setOut := p.deps.Runner.Run(p.ctx, "/usr/bin/security", []string{"default-keychain", "-d", "user", "-s", hostKeychain}, RunOptions{
		Env:     profileEnv,
		Timeout: 5 * time.Second,
	})
	if setOut.Err != nil || setOut.ExitCode != 0 {
		return &Result{
			OK:      false,
			Error:   "codebuddy_desktop_keychain_unavailable",
			Reason:  "desktop_keychain_reference_failed",
			Message: launchErrorMessage("codebuddy_desktop_keychain_unavailable"),
		}
	}
	if p.readMacDefaultKeychain(profileEnv) != hostKeychain {
		return &Result{
			OK:      false,
			Error:   "codebuddy_desktop_keychain_unavailable",
			Reason:  "desktop_keychain_reference_unavailable",
			Message: launchErrorMessage("codebuddy_desktop_keychain_unavailable"),
		}
	}
	return nil
}

func (p *desktopPrepContext) readMacDefaultKeychain(env []string) string {
	out := p.deps.Runner.Run(p.ctx, "/usr/bin/security", []string{"default-keychain", "-d", "user"}, RunOptions{
		Env:     env,
		Timeout: 5 * time.Second,
	})
	if out.Err != nil || out.ExitCode != 0 {
		return ""
	}
	var val string
	if json.Unmarshal([]byte(strings.TrimSpace(out.Stdout)), &val) != nil {
		return ""
	}
	if filepath.IsAbs(val) {
		return val
	}
	return ""
}

func (p *desktopPrepContext) prepareCodebuddyIdeBridge() (string, string, error) {
	provider := strings.ToLower(strings.TrimSpace(p.req.Provider))
	if provider != "codebuddy" && provider != "codebuddycn" {
		return "", "", nil
	}
	if p.repoRoot == "" {
		return "", "", nil
	}
	runtimeDir := filepath.Join(p.repoRoot, "lib", "runtime")
	sources := []string{
		"codebuddy-ide-bridge-extension.cjs",
		"codebuddy-ide-bridge-files.js",
		"native-session-bridge-files.js",
	}
	hash := sha256.New()
	sourceContents := make(map[string][]byte, len(sources))
	for _, name := range sources {
		raw, err := os.ReadFile(filepath.Join(runtimeDir, name))
		if err != nil {
			// 未部署插件源文件时不阻塞启动。
			return "", "", nil
		}
		sourceContents[name] = raw
		hash.Write(raw)
	}
	uid := extractCodebuddyUID(p.snapshot.NativeAuthJSON)
	if !codebuddyUIDRegexp.MatchString(uid) {
		return "", "", nil
	}

	productFile := ""
	if p.resolved.BundlePath != "" {
		productFile = filepath.Join(p.resolved.BundlePath, "Contents", "Resources", "app", "product.json")
	} else if p.resolved.ExecutablePath != "" {
		productFile = filepath.Join(filepath.Dir(p.resolved.ExecutablePath), "resources", "app", "product.json")
	}
	if productFile == "" {
		return "", "", nil
	}
	productRaw, err := os.ReadFile(productFile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "codebuddy_ide_product_metadata_missing", err
		}
		return "", "codebuddy_ide_bridge_prepare_failed", err
	}
	var product map[string]any
	if json.Unmarshal(productRaw, &product) != nil || product == nil {
		return "", "codebuddy_ide_product_metadata_missing", errors.New("product.json invalid")
	}
	dataFolderName := stringField(product, "dataFolderName")
	if !codebuddyDotRegexp.MatchString(dataFolderName) {
		return "", "codebuddy_ide_product_metadata_missing", errors.New("dataFolderName missing")
	}

	if realProfile, err := filepath.EvalSymlinks(p.profileDir); err == nil && filepath.Clean(realProfile) != filepath.Clean(p.profileDir) {
		return "", "codebuddy_ide_profile_mismatch", errors.New("profile symlink mismatch")
	}

	extensionsDir := filepath.Join(p.profileDir, dataFolderName, "extensions")
	if err := os.MkdirAll(extensionsDir, 0o700); err != nil {
		return "", "codebuddy_ide_bridge_prepare_failed", err
	}
	if realExt, err := filepath.EvalSymlinks(extensionsDir); err == nil && filepath.Clean(realExt) != filepath.Clean(extensionsDir) {
		return "", "codebuddy_ide_extensions_not_private", errors.New("extensions dir not private")
	}

	version := "0.1.0-h" + hex.EncodeToString(hash.Sum(nil))[:12]
	extFolderName := codebuddyIdeExtID + "-" + version
	extensionPath := filepath.Join(extensionsDir, extFolderName)
	mailboxDir := filepath.Join(p.profileDir, ".aih-runtime", "codebuddy-ide-bridge")
	for _, dir := range []string{
		extensionPath,
		mailboxDir,
		filepath.Join(mailboxDir, "hosts"),
		filepath.Join(mailboxDir, "requests"),
		filepath.Join(mailboxDir, "results"),
	} {
		if err := ensurePrivateDirectory(dir, "codebuddy_ide_extensions_not_private"); err != nil {
			return "", "codebuddy_ide_bridge_prepare_failed", err
		}
	}
	for _, name := range sources {
		if err := writeBytesAtomic(filepath.Join(extensionPath, name), sourceContents[name], 0o600); err != nil {
			return "", "codebuddy_ide_bridge_prepare_failed", err
		}
	}

	appSupportParts := []string{".local", "share"}
	switch p.platformKey {
	case "darwin":
		appSupportParts = []string{"Library", "Application Support"}
	case "windows":
		appSupportParts = []string{"AppData", "Local"}
	}
	historyRoot := filepath.Join(append(append([]string{p.profileDir}, appSupportParts...), "CodeBuddyExtension", "Data", uid, "CodeBuddyIDE", uid, "history")...)
	binding := map[string]any{
		"version":     version,
		"provider":    provider,
		"accountRef":  p.req.AccountRef,
		"userId":      uid,
		"profileDir":  p.profileDir,
		"historyRoot": historyRoot,
		"mailboxDir":  mailboxDir,
	}
	if err := writeJSONAtomic(filepath.Join(extensionPath, "binding.json"), binding); err != nil {
		return "", "codebuddy_ide_bridge_prepare_failed", err
	}
	pkgDoc := map[string]any{
		"name":                  "aih-native-session-bridge",
		"publisher":             "ai-home",
		"version":               version,
		"engines":               map[string]any{"vscode": "^1.90.0"},
		"main":                  "./codebuddy-ide-bridge-extension.cjs",
		"activationEvents":      []string{"onStartupFinished"},
		"extensionDependencies": []string{"Tencent-Cloud.coding-copilot"},
		"extensionKind":         []string{"ui"},
		"capabilities":          map[string]any{"untrustedWorkspaces": map[string]any{"supported": false}},
	}
	if err := writeJSONAtomic(filepath.Join(extensionPath, "package.json"), pkgDoc); err != nil {
		return "", "codebuddy_ide_bridge_prepare_failed", err
	}

	manifestPath := filepath.Join(extensionsDir, "extensions.json")
	var rows []map[string]any
	if raw, err := os.ReadFile(manifestPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if json.Unmarshal(raw, &rows) != nil {
			return "", "codebuddy_ide_extension_manifest_invalid", errors.New("extensions.json invalid")
		}
	}
	filtered := make([]map[string]any, 0, len(rows)+1)
	for _, row := range rows {
		if idMap, ok := row["identifier"].(map[string]any); ok && stringField(idMap, "id") == codebuddyIdeExtID {
			continue
		}
		filtered = append(filtered, row)
	}
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(extensionPath)}).String()
	filtered = append(filtered, map[string]any{
		"identifier": map[string]any{"id": codebuddyIdeExtID},
		"version":    version,
		"location": map[string]any{
			"$mid":     1,
			"scheme":   "file",
			"path":     filepath.ToSlash(extensionPath),
			"fsPath":   extensionPath,
			"external": fileURL,
		},
		"relativeLocation": extFolderName,
		"metadata": map[string]any{
			"source":         "vsix",
			"targetPlatform": "undefined",
		},
	})
	if err := writeJSONAtomic(manifestPath, filtered); err != nil {
		return "", "codebuddy_ide_bridge_prepare_failed", err
	}
	return extensionsDir, "", nil
}

func extractCodebuddyUID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil || root == nil {
		return ""
	}
	creds, _ := root["credentials"].(map[string]any)
	if creds == nil {
		creds = root
	}
	auth, _ := creds["auth"].(map[string]any)
	if auth == nil {
		return ""
	}
	return stringField(auth, "uid", "userId", "user_id")
}

// --- Kiro Runtime Home ---

func prepareKiroRuntimeHome(profileDir, hostHomeDir, platformKey string) error {
	if strings.TrimSpace(profileDir) == "" {
		return nil
	}
	if hostHomeDir != "" && filepath.Clean(profileDir) == filepath.Clean(hostHomeDir) {
		return errors.New("kiro_runtime_home_not_isolated")
	}
	if err := ensurePrivateDirectory(profileDir, "kiro_runtime_directory_not_private"); err != nil {
		return err
	}
	var appSegments []string
	switch platformKey {
	case "darwin":
		appSegments = []string{"Library", "Application Support", "kiro-cli"}
	case "linux":
		appSegments = providerroot.HostAuthRoot("kiro")
	}
	ensureAccountRel := func(rel []string) error {
		full := filepath.Join(append([]string{profileDir}, rel...)...)
		if info, err := os.Lstat(full); err == nil && info.Mode()&os.ModeSymlink != 0 && hostHomeDir != "" {
			if target, rerr := os.Readlink(full); rerr == nil {
				resolvedTarget := target
				if !filepath.IsAbs(resolvedTarget) {
					resolvedTarget = filepath.Join(filepath.Dir(full), resolvedTarget)
				}
				hostTarget := filepath.Join(append([]string{hostHomeDir}, rel...)...)
				if filepath.Clean(resolvedTarget) == filepath.Clean(hostTarget) {
					_ = os.Remove(full)
				}
			}
		}
		return ensurePrivateDirectory(full, "kiro_runtime_directory_not_private")
	}
	for _, rel := range [][]string{{"tmp"}, {".config"}, {".local"}} {
		if err := ensureAccountRel(rel); err != nil {
			return err
		}
	}
	if len(appSegments) == 0 {
		return nil
	}
	for i := 1; i <= len(appSegments); i++ {
		if err := ensureAccountRel(appSegments[:i]); err != nil {
			return err
		}
	}
	targetDB := filepath.Join(profileDir, "data.sqlite3")
	nativeDB := filepath.Join(append([]string{profileDir}, append(appSegments, "data.sqlite3")...)...)
	if info, err := os.Lstat(nativeDB); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if linkDest, rerr := os.Readlink(nativeDB); rerr == nil {
				if !filepath.IsAbs(linkDest) {
					linkDest = filepath.Join(filepath.Dir(nativeDB), linkDest)
				}
				if filepath.Clean(linkDest) == filepath.Clean(targetDB) {
					return nil
				}
			}
		}
		return errors.New("kiro_native_database_path_conflict")
	} else if !os.IsNotExist(err) {
		return err
	}
	relTarget, err := filepath.Rel(filepath.Dir(nativeDB), targetDB)
	if err != nil {
		relTarget = targetDB
	}
	return os.Symlink(relTarget, nativeDB)
}

// --- Shared Host Data Roots ---

type sharedDataRootSpec struct {
	projection []string
	host       []string
}

func sharedDataRootsForProvider(provider, platformKey string) []sharedDataRootSpec {
	p := strings.ToLower(strings.TrimSpace(provider))
	codebuddyRoots := func(appDataName string) []sharedDataRootSpec {
		if platformKey != "darwin" {
			return nil
		}
		hostBase := []string{"Library", "Application Support", appDataName}
		return []sharedDataRootSpec{
			{
				projection: []string{"electron-user-data", "User", "globalStorage", "tencent-cloud.coding-copilot"},
				host:       append(append([]string(nil), hostBase...), "User", "globalStorage", "tencent-cloud.coding-copilot"),
			},
			{
				projection: []string{"electron-user-data", "codebuddy-sessions.vscdb"},
				host:       append(append([]string(nil), hostBase...), "codebuddy-sessions.vscdb"),
			},
		}
	}
	switch p {
	case "codebuddy":
		return codebuddyRoots("CodeBuddy")
	case "codebuddycn":
		return codebuddyRoots("CodeBuddy CN")
	case "workbuddy":
		return []sharedDataRootSpec{
			{projection: providerroot.ConfigRoot("workbuddy"), host: providerroot.ConfigRoot("workbuddy")},
			{projection: providerroot.ConfigRoot("workbuddycn"), host: providerroot.ConfigRoot("workbuddycn")},
			{projection: []string{".sheetagent"}, host: []string{".sheetagent"}},
			{projection: []string{"WorkBuddy AI"}, host: []string{"WorkBuddy AI"}},
			{projection: []string{"Library", "Application Support", "WorkBuddy AI"}, host: []string{"Library", "Application Support", "WorkBuddy AI"}},
		}
	case "workbuddycn":
		return []sharedDataRootSpec{
			{projection: providerroot.ConfigRoot("workbuddycn"), host: providerroot.ConfigRoot("workbuddycn")},
			{projection: []string{".sheetagent"}, host: []string{".sheetagent"}},
			{projection: []string{"WorkBuddy"}, host: []string{"WorkBuddy"}},
			{projection: []string{"Library", "Application Support", "WorkBuddy"}, host: []string{"Library", "Application Support", "WorkBuddy"}},
		}
	default:
		return nil
	}
}

func linkSharedHostDataRoots(provider, profileDir, hostHomeDir, platformKey string) error {
	if strings.TrimSpace(profileDir) == "" || strings.TrimSpace(hostHomeDir) == "" {
		return nil
	}
	if filepath.Clean(profileDir) == filepath.Clean(hostHomeDir) {
		return nil
	}
	entries := sharedDataRootsForProvider(provider, platformKey)
	for _, spec := range entries {
		projPath := filepath.Join(append([]string{profileDir}, spec.projection...)...)
		hostPath := filepath.Join(append([]string{hostHomeDir}, spec.host...)...)
		if err := linkOneSharedDataRoot(projPath, hostPath); err != nil {
			return err
		}
	}
	return nil
}

func linkOneSharedDataRoot(projPath, hostPath string) error {
	projInfo, projErr := os.Lstat(projPath)
	if projErr != nil && !os.IsNotExist(projErr) {
		return projErr
	}
	if projErr == nil && projInfo.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(projPath)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(projPath), target)
		}
		if filepath.Clean(target) == filepath.Clean(hostPath) {
			return nil
		}
		return errors.New("desktop_data_root_not_shared")
	}

	_, hostErr := os.Lstat(hostPath)
	if hostErr != nil && !os.IsNotExist(hostErr) {
		return hostErr
	}
	hostExists := hostErr == nil

	if projErr == nil {
		if !projInfo.IsDir() && !projInfo.Mode().IsRegular() {
			return errors.New("desktop_data_root_not_shared")
		}
		hasData := projInfo.Mode().IsRegular()
		if projInfo.IsDir() {
			items, err := os.ReadDir(projPath)
			if err != nil {
				return err
			}
			hasData = len(items) > 0
		}
		if hasData {
			if hostExists {
				return errors.New("desktop_data_root_not_shared")
			}
			if err := os.MkdirAll(filepath.Dir(hostPath), 0o700); err != nil {
				return err
			}
			if err := os.Rename(projPath, hostPath); err != nil {
				return err
			}
		} else {
			if err := os.Remove(projPath); err != nil {
				return err
			}
			if !hostExists {
				return nil
			}
		}
	} else if !hostExists {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(projPath), 0o700); err != nil {
		return err
	}
	return os.Symlink(hostPath, projPath)
}

// --- Shared Small Helpers ---

func ensurePrivateDirectory(dirPath, errCode string) error {
	if info, err := os.Lstat(dirPath); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New(errCode)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(dirPath, 0o700)
}

func ensureAccountPrivateUserDataDir(userDataDir string) error {
	if info, err := os.Lstat(userDataDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if remErr := os.Remove(userDataDir); remErr != nil {
				return remErr
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(userDataDir, 0o700)
}

func overrideEnvHome(environ []string, homeDir string) []string {
	m := envSliceToMap(environ)
	setEnvKey(m, "HOME", homeDir)
	return mapToEnvSlice(m)
}

func findNodeExecutable(environ []string, platformKey string) string {
	m := envSliceToMap(environ)
	if custom := firstEnvValue(m, "AIH_NODE_BIN", "NODE_BIN"); custom != "" && isExecutableFile(custom, platformKey) {
		return custom
	}
	if exe, err := os.Executable(); err == nil && strings.Contains(strings.ToLower(filepath.Base(exe)), "node") {
		return exe
	}
	candidates := []string{"node"}
	if platformKey == "windows" {
		candidates = []string{"node.exe", "node"}
	}
	for _, dir := range hostSearchDirectories(environ, platformKey) {
		for _, name := range candidates {
			full := filepath.Join(dir, name)
			if isExecutableFile(full, platformKey) {
				return full
			}
		}
	}
	return "node"
}

func hostSearchDirectories(environ []string, platformKey string) []string {
	m := envSliceToMap(environ)
	pathVal := firstEnvValue(m, "PATH")
	sep := ":"
	if platformKey == "windows" {
		sep = ";"
	}
	dirs := strings.Split(pathVal, sep)
	if platformKey == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	} else if platformKey == "linux" {
		dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/bin")
	}
	out := make([]string, 0, len(dirs))
	seen := make(map[string]struct{}, len(dirs))
	for _, d := range dirs {
		trimmed := strings.TrimSpace(d)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func (deps NativeLauncherDependencies) nowTime() time.Time {
	if deps.Now != nil {
		return deps.Now()
	}
	return time.Now()
}

func (deps NativeLauncherDependencies) sleepFn() func(context.Context, time.Duration) error {
	if deps.Sleep != nil {
		return deps.Sleep
	}
	return defaultSleep
}

func (deps NativeLauncherDependencies) currentEnviron() []string {
	if deps.Environ != nil {
		return append([]string(nil), deps.Environ()...)
	}
	return os.Environ()
}

func isValidCLIAccountIDText(raw string) bool {
	if raw == "" {
		return false
	}
	_, err := strconv.ParseInt(raw, 10, 64)
	return err == nil
}

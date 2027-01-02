package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/host/aihaccount"
	"github.com/madou1217/ai_home/internal/host/aihcli"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/completion"
	"github.com/madou1217/ai_home/internal/runtime/nettrace"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/termtext"
)

const (
	managementHTTPTimeout = 10 * time.Second
)

// defaultGatewayBaseURL 的主机与端口来自 application/serverconfig 的共享监听契约。
var defaultGatewayBaseURL = serverconfig.BaseURL(serverconfig.DefaultHost, serverconfig.DefaultPort, "")

var errInvalidCommand = errors.New("aih 命令无效")

// providerApplication 是命令入口依赖的最小 Host 端口。
type providerApplication interface {
	Run(
		ctx context.Context,
		providerID string,
		arguments []string,
		gateway aihcli.GatewayConfig,
	) error
	Close() error
}

// commandRuntime 隔离环境、用户目录、终端 I/O 和 Composition Root 创建。
type commandRuntime struct {
	activity      *commandActivity
	lookupEnv     func(string) (string, bool)
	userHomeDir   func() (string, error)
	stdin         io.Reader
	stdout        io.Writer
	stderr        io.Writer
	managementAPI managementapi.HTTPClient
	newApp        func(context.Context, aihcli.Options) (providerApplication, error)
	// newAccountApp 仅为旧测试替身保留；生产账号命令全部使用 Management API。
	newAccountApp func(context.Context, aihaccount.Options) (accountApplication, error)
}

// defaultCommandRuntime 绑定真实操作系统环境和 Go Composition Root。
func defaultCommandRuntime() commandRuntime {
	return commandRuntime{
		lookupEnv:   os.LookupEnv,
		userHomeDir: os.UserHomeDir,
		stdin:       os.Stdin,
		stdout:      termtext.WrapWriter(os.Stdout),
		stderr:      termtext.WrapWriter(os.Stderr),
		managementAPI: &http.Client{
			Timeout: managementHTTPTimeout,
		},
		newApp: func(ctx context.Context, options aihcli.Options) (providerApplication, error) {
			return aihcli.New(ctx, options)
		},
	}
}

// run 只解析 aih 根命令；Provider 参数由官方 CLI 和双模式意图解析器处理。
func run(ctx context.Context, arguments []string, runtime commandRuntime) error {
	if ctx == nil || runtime.lookupEnv == nil || runtime.userHomeDir == nil ||
		runtime.stdin == nil || runtime.stdout == nil || runtime.stderr == nil ||
		runtime.managementAPI == nil ||
		runtime.newApp == nil {
		return errInvalidCommand
	}
	if len(arguments) == 0 {
		if handled, err := runCommandNavigator(ctx, runtime); handled {
			return err
		}
	}
	if len(arguments) == 0 || isRootHelp(arguments[0]) {
		if !renderRootHelpHUD(runtime) {
			writeUsage(runtime.stdout)
		}
		return nil
	}
	providerID := arguments[0]
	if providerID == "uninstall" {
		return runUninstallCommand(ctx, arguments[1:], runtime)
	}
	// 发行包的 install.sh / deploy-server 都以 `aih install` 作为唯一安装入口。
	if providerID == "install" {
		return runInstallCommand(ctx, arguments[1:], runtime)
	}
	if providerID == "__complete" {
		return runCompleteEntry(arguments[1:], runtime)
	}
	if providerID == "__suggest" {
		return runSuggestEntry(arguments[1:], runtime)
	}
	if providerID == "__learn" {
		return runLearnEntry(arguments[1:], runtime)
	}
	if providerID == "__remote_ws__" {
		return runRemoteWorkspace(arguments[1:], runtime)
	}
	if providerID == "__usage-probe" {
		return runUsageProbe(arguments[1:], runtime)
	}
	if providerID == "__ssh_mcp__" {
		return runSSHMCPServer(arguments[1:], runtime)
	}
	if providerID == "__background" {
		return runBackgroundSupervisorCommand(arguments[1:], runtime)
	}
	// 模型查看先于任何原生启动分流，不能把 models 当作原生提示词。
	if handled, err := runModelsCommand(ctx, arguments, runtime); handled {
		return err
	}
	// 外部 harness（pi / dsh / dsh-tui）是 `aih <id>` 的一等命令，先于 Provider
	// 合同分流：它们没有上游协议，不能按未知 Provider 处理。Go 直接启动，不再
	// 转交 Node 旧入口（旧委派会让 aih 在子 shell 里短路成「启动请求无效」）。
	if harness, external := harnesses.Get(providerID); external {
		return runHarnessShorthand(harness.ID, arguments, runtime)
	}
	// `aih <数字> …`：数字是 CLI 账号编号，只有恰好一个 Provider 拥有时才可解释。
	// 多个 Provider 都存在同一编号时明确报未知命令，不猜归属。
	if isNumericToken(providerID) {
		if provider, resolved := resolveUniqueProviderForCLIAccountID(ctx, providerID, runtime); resolved {
			return runProviderLaunch(ctx, provider, arguments, runtime)
		}
		return runUnknownRootCommand(providerID, runtime)
	}
	if providerID == "man" {
		if _, err := runMan(arguments, runtime); err != nil {
			return err
		}
		return nil
	}
	if providerID == "title" {
		return runTitleCommand(ctx, arguments[1:], runtime)
	}
	if providerID == "md" || providerID == "markdown" {
		return runMarkdown(ctx, arguments[1:], runtime)
	}
	// `aih 文档.md`：Markdown 路径本身就是命令，省掉 md 前缀。
	if isMarkdownDocumentArgument(providerID) {
		return runMarkdown(ctx, arguments, runtime)
	}
	if providerID == "network" {
		return runNetwork(ctx, arguments[1:], runtime)
	}
	if providerID == "plugin" {
		return runPlugin(ctx, arguments[1:], runtime)
	}
	if providerID == "desktop" {
		return runDesktop(ctx, arguments[1:], runtime)
	}
	if providerID == "toolkit" {
		return runToolkit(ctx, arguments[1:], runtime)
	}
	if providerID == "agent" {
		return runAgent(arguments[1:], runtime)
	}
	if providerID == "claim" {
		return runClaim(ctx, arguments[1:], runtime)
	}
	if providerID == "edge" {
		return runEdge(ctx, arguments[1:], runtime)
	}
	if providerID == "shell" {
		return runShell(arguments[1:], runtime)
	}
	if providerID == "ssh" {
		return runSSH(ctx, arguments[1:], runtime)
	}
	if providerID == "clip" {
		return runClip(ctx, arguments[1:], runtime)
	}
	if providerID == "todo" || providerID == "todolist" {
		return runTodoCommand(ctx, arguments[1:], runtime)
	}
	if providerID == "launch" {
		return runLaunch(ctx, arguments[1:], runtime)
	}
	if providerID == "ssh-clipboard" {
		return runSSHClipboard(arguments[1:], runtime)
	}
	if providerID == "clip-agent" {
		return runClipAgent(arguments[1:], runtime)
	}
	if providerID == "proxy" {
		return runProxyCommand(ctx, arguments[1:], runtime)
	}
	if providerID == "app" || providerID == "--app" || providerID == "--application" {
		return runAppCommand(ctx, arguments[1:], runtime)
	}
	if providerID == "collab" {
		return runCollab(ctx, arguments[1:], runtime)
	}
	if providerID == "harness" {
		return runHarness(arguments[1:], runtime)
	}
	if providerID == "skill" {
		return runSkill(ctx, arguments[1:], runtime)
	}
	if providerID == "mcp" {
		return runMCP(ctx, arguments[1:], runtime)
	}
	if providerID == "native" && len(arguments) >= 2 && arguments[1] == "plugin" {
		return runNativePlugin(ctx, arguments[2:], runtime)
	}
	if providerID == "native" {
		if len(arguments) >= 2 && isRootHelp(arguments[1]) {
			writeNativePluginUsage(runtime.stdout)
			return nil
		}
		if terminalWriterIsTTY(runtime.stderr) {
			writeNativePluginUsage(runtime.stderr)
			return cliExitCode{code: 1}
		}
		_, _ = fmt.Fprintln(runtime.stderr, "[aih] Usage: aih native plugin ...")
		return cliExitCode{code: 1}
	}
	if providerID == "provider" {
		return runProviderCommand(ctx, arguments, runtime)
	}
	if providerID == "zcode-url" {
		return runZcodeURL(ctx, arguments, runtime)
	}
	if providerID == "update" {
		return runUpdate(ctx, arguments[1:], runtime)
	}
	if providerID == "backup" {
		return runBackup(ctx, arguments[1:], runtime)
	}
	if providerID == "claude" && !commandNeedsNativeStore(providerID, arguments[1:]) {
		configured, configErr := withClaudeGatewayConfig(ctx, runtime)
		if configErr != nil {
			return configErr
		}
		runtime = configured
	}
	if providerID == "__codex-cli-startup" {
		return runCodexCLIStartup(ctx, arguments[1:], runtime)
	}
	if providerID == "__codex-cli-app-server" {
		return runCodexCLIAppServer(ctx, arguments[1:], runtime)
	}
	if providerID == "__codex-app-server-stdio" {
		return runCodexAppServerStdio(ctx, arguments[1:], runtime)
	}
	if providerID == "__codex-cli-resume" {
		return runCodexCLIResume(ctx, arguments[1:], runtime)
	}
	if providerID == "__codex-default-cli" {
		return runCodexDefaultCLI(ctx, arguments[1:], runtime)
	}
	if providerID == "__claude-desktop-credential" {
		return runClaudeDesktopCredential(ctx, arguments[1:], runtime)
	}
	if providerID == "__desktop-client-paths" {
		if len(arguments) != 1 {
			return errInvalidCommand
		}
		return runDesktopClientPaths(ctx, runtime)
	}
	if providerID == "__codex-desktop-detect" {
		if len(arguments) != 1 {
			return errInvalidCommand
		}
		return runCodexDesktopDetect(ctx, runtime)
	}
	if providerID == "__claude-desktop-detect" && len(arguments) == 1 {
		return runClaudeDesktopDetect(ctx, runtime)
	}
	if providerID == "__claude-desktop-launch" {
		if len(arguments) != 1 {
			return errInvalidCommand
		}
		return runClaudeDesktopLaunch(ctx, runtime)
	}
	if providerID == "__claude-desktop-config" && len(arguments) == 1 {
		return runClaudeDesktopConfig(ctx, runtime)
	}
	if providerID == "__provider-hook-config" && len(arguments) == 1 {
		return runProviderHookConfig(ctx, runtime)
	}
	if providerID == "__backup-accounts" {
		return runBackupAccounts(ctx, arguments[1:], runtime)
	}
	if providerID == "failure-policy" {
		return runFailurePolicy(ctx, arguments[1:], runtime)
	}
	if providerID == "client-keys" || providerID == "apikeys" {
		return runClientKeys(ctx, arguments[1:], runtime)
	}
	if providerID == "limits" {
		return runLimits(ctx, arguments[1:], runtime)
	}
	if providerID == accountCommandName {
		return runAccount(ctx, arguments[1:], runtime)
	}
	// aih ls [id] [--scope ...]：全量账号列表。
	if providerID == "ls" {
		return runGlobalAccountList(ctx, arguments[1:], runtime)
	}
	// aih ss|sessions --list/-l/--detail：只读列出全部受管持久会话。
	if providerID == "ss" || providerID == "sessions" {
		return runGlobalSessions(ctx, arguments[1:], runtime)
	}
	if providerID == "__terminal-sessions" {
		return runTerminalSessionsEntry(ctx, arguments[1:], runtime)
	}
	if providerID == "help" {
		if len(arguments) == 2 && arguments[1] == "exec" {
			_, _ = fmt.Fprint(runtime.stdout, commandProxyUsage)
			return nil
		}
		// 只对“有专用帮助文本”的 Provider 展开：CLI 四支 + 纯桌面端（workbuddy）。
		// 其它已注册 Provider（gemini / agy / qoder …）没有专用帮助，交给下面的非法命令分支。
		if len(arguments) == 2 && providerHelpSupported(arguments[1]) {
			writeProviderUsage(runtime.stdout, arguments[1])
			return nil
		}
		if len(arguments) == 2 && arguments[1] == accountCommandName {
			writeAccountUsage(runtime.stdout)
			return nil
		}
		if len(arguments) != 1 {
			return errInvalidCommand
		}
		if !renderRootHelpHUD(runtime) {
			writeUsage(runtime.stdout)
		}
		return nil
	}
	// aih <provider|name|glob> ls：provider 位支持子串与通配选择器（如 buddy、'*buddy*'、'*'），
	// 必须在「未知根命令」拦截之前分流，否则文档示例 aih '*buddy*' ls 会直接报未识别命令。
	if len(arguments) >= 2 && (arguments[1] == "ls" || arguments[1] == "list") {
		return runProviderList(ctx, providerID, arguments[2:], runtime)
	}
	// 未知根命令不再回落 Node 入口：给出同一条黄色提示与根用法，退出码 2，
	// 与 shell 拼写纠正集成保持同一契约。
	if !isRegisteredProvider(providerID) {
		return runUnknownRootCommand(providerID, runtime)
	}
	// Provider 限定的备份命令由 Go 执行：请求只带该 Provider，不从旧的
	// CLI 规划器绕行。
	if len(arguments) >= 2 && arguments[1] == "export" {
		return runProviderExport(ctx, providerID, arguments[2:], runtime)
	}
	if len(arguments) >= 2 && arguments[1] == "import" {
		return runProviderImport(ctx, providerID, arguments[2:], runtime)
	}
	// Preserve the native boundary before interpreting any provider action. The
	// launch intent parses only the prefix and strips the marker at its boundary.
	if aihcli.SupportsNativeCLI(providerID) && containsArgument(arguments[1:], "--") {
		return runProviderLaunch(ctx, providerID, arguments[1:], runtime)
	}
	if len(arguments) >= 2 && arguments[1] == "update" && providerBinaryName(providerID) != "" {
		return runProviderUpdate(ctx, providerID, arguments[2:], runtime)
	}
	if len(arguments) >= 2 && arguments[1] == "install" && providerBinaryName(providerID) != "" {
		return runProviderInstall(ctx, providerID, arguments[2:], runtime)
	}
	if writeSessionVerbHelp(providerID, arguments, runtime) {
		return nil
	}
	// aih codex mobile|set-mobile|unset-mobile：Codex App 账号绑定（服务端写 hook state）。
	if len(arguments) >= 2 && (arguments[1] == "mobile" || arguments[1] == "set-mobile" || arguments[1] == "unset-mobile") {
		return runProviderMobile(ctx, providerID, arguments[1:], runtime)
	}
	if providerID == "codex" && len(arguments) >= 2 && arguments[1] == "gateway-auth" {
		return runCodexGatewayAuth(ctx, arguments[2:], runtime)
	}
	if providerID == "codex" && len(arguments) >= 2 && arguments[1] == "effort" {
		return runCodexEffort(arguments[2:], runtime)
	}
	if providerID == "codex" && len(arguments) >= 2 && arguments[1] == "model" {
		return runCodexModel(arguments[2:], runtime)
	}
	// aih codex policy [show|set <sandbox>]：app-state 的 policy:exec。
	if len(arguments) >= 2 && arguments[1] == "policy" {
		return runProviderPolicy(ctx, providerID, arguments[2:], runtime)
	}
	// aih <family> [<账号>] resume|fork ... → 官方 CLI 的 --resume/--continue；
	// 家族没有 fork 入口时在这里明确拒绝，不把动词当消息发给 CLI。
	if codebuddyfamilystorage.IsFamilyProvider(providerID) {
		// `--` 之后是原生参数逃生门：不再解析 aih 统一动词。
		stripped, escaped := stripNativeEscapeMarker(arguments)
		arguments = stripped
		if !escaped {
			rewritten, handled, verbErr := rewriteFamilySessionVerb(ctx, providerID, arguments, runtime)
			if handled {
				if verbErr != nil {
					return verbErr
				}
				arguments = rewritten
			}
		}
	}
	// 终端图标对所有 Provider 通用：图标与 GUID 都来自 Provider 合同与内嵌资产，
	// 不依赖账号投影或家族站点，因此不受家族分支限制。
	if len(arguments) >= 2 && (arguments[1] == "terminal-icon" || arguments[1] == "terminal-icons") {
		return runProviderTerminalIcon(ctx, providerID, arguments[2:], runtime)
	}
	// 删除投影已全量迁入 Go deletionprojection（不再保留外部钩子表），
	// 所有 Provider 的 delete/deleteall 都由 Go Server 承担。
	if len(arguments) >= 2 && arguments[1] == "delete" {
		return runProviderDelete(ctx, providerID, arguments[2:], runtime)
	}
	if len(arguments) == 2 && (arguments[1] == "deleteall" || arguments[1] == "delete-all") {
		return runProviderDelete(ctx, providerID, []string{"deleteall"}, runtime)
	}
	// 本机账号扫描对所有 Provider 是同一份数据面；Provider 名只用于输出上下文。
	if len(arguments) >= 2 && arguments[1] == "detect" {
		return runProviderDetect(ctx, providerID, arguments[2:], runtime)
	}
	if len(arguments) >= 2 && codebuddyfamilystorage.IsFamilyProvider(providerID) {
		switch arguments[1] {
		case "detect":
			return runProviderDetect(ctx, providerID, arguments[2:], runtime)
		}
	}
	// 自动换号是全局设置（额度事实与账号池跨 Provider 共用），任何 Provider 的
	// 入口都读写同一份 config:usage，不需要限定家族。
	if len(arguments) >= 2 && arguments[1] == "auto-switch" {
		return runProviderAutoSwitch(ctx, providerID, arguments[2:], runtime)
	}
	if providerID == "codex" && isCodexRawVersionFlag(arguments[1:]) {
		return runCodexRawVersion(ctx, arguments[1:], runtime)
	}
	if len(arguments) >= 2 && arguments[1] == "version" && providerBinaryName(providerID) != "" {
		return runProviderVersion(ctx, providerID, arguments[2:], runtime)
	}
	if _, ok := providerHomePolicy(providerID); ok {
		if len(arguments) >= 2 && arguments[1] == "home" {
			return runProviderHome(ctx, providerID, arguments[2:], runtime)
		}
		if len(arguments) == 3 && arguments[2] == "home" {
			return runProviderHome(ctx, providerID, []string{arguments[1]}, runtime)
		}
	}
	if len(arguments) >= 2 && (arguments[1] == "usage" || arguments[1] == "stats" || arguments[1] == "--usage") {
		return runProviderUsage(ctx, providerID, arguments[2:], runtime)
	}
	if len(arguments) >= 2 && arguments[1] == "login" {
		return runProviderLogin(ctx, providerID, arguments[2:], runtime)
	}
	// Read-only shorthand; never pass "default" to a native CLI as a prompt.
	if len(arguments) >= 2 && arguments[1] == "default" && isRegisteredProvider(providerID) {
		if providerID == "codex" {
			return runCodexDefaultShow(ctx, arguments[2:], runtime)
		}
		if len(arguments) == 3 && isRootHelp(arguments[2]) {
			helpOut, done := ofHelpOutput(runtime.stdout)
			_, _ = fmt.Fprintf(helpOut, "用法: aih %s default\n只读显示目标 Server 的默认账号；等价于 aih account default show %s。\n", providerID, providerID)
			done()
			return nil
		}
		if len(arguments) != 2 {
			return fmt.Errorf("%w: 用法: aih %s default", errInvalidCommand, providerID)
		}
		return runAccountDefaultShow(ctx, providerID, runtime)
	}
	if len(arguments) >= 2 && (arguments[1] == "set-default" || arguments[1] == "unset-default") {
		return runProviderDefaultCommand(ctx, providerID, arguments[1:], runtime)
	}
	if isRegisteredProvider(providerID) && len(arguments) >= 2 {
		if accountToken, wantRestart, force, valid := parseProviderClientRestartArgs(arguments[1:]); wantRestart {
			if !valid {
				return fmt.Errorf("%w: 用法: aih %s [<id>] [--restart-client|--force-quit-client]", errInvalidCommand, providerID)
			}
			return runProviderClientRestart(ctx, providerID, accountToken, force, runtime)
		}
	}
	if providerID == "codex" && len(arguments) >= 2 && arguments[1] == "history-scope" {
		return runCodexHistoryScopeCommand(ctx, arguments[2:], runtime)
	}
	if len(arguments) >= 2 && (arguments[1] == "sessions" || arguments[1] == "ss") && (containsArgument(arguments[2:], "--history") || containsArgument(arguments[2:], "--all")) {
		return runProviderSessionsHistory(ctx, providerID, arguments[2:], runtime)
	}
	if len(arguments) >= 2 && (arguments[1] == "sessions" || arguments[1] == "ss") {
		return runProviderSessionsList(ctx, providerID, arguments[2:], runtime)
	}
	// Codex resume may target a thread whose prior process still owns the
	// global writer lock. Resolve the exact thread before native argv rewrite.
	if providerID == "codex" && len(arguments) >= 2 {
		if threadID, ok := codexResumeThreadID(arguments); ok {
			if handled, err := attachCodexTmuxIfRunning(ctx, runtime, threadID); handled {
				return err
			}
			if err := ensureCodexResumeAvailable(threadID, runtime); err != nil {
				return err
			}
		}
	}
	if len(arguments) == 2 && isCLIProvider(providerID) &&
		isRootHelp(arguments[1]) {
		writeProviderUsage(runtime.stdout, providerID)
		return nil
	}
	// 非家族但已由 Go 承接原生启动的 Provider：resume/fork 统一动词按合同旗标
	// 改写（家族在上面已单独处理）。未声明的能力明确拒绝，不把动词当消息发出去。
	if !codebuddyfamilystorage.IsFamilyProvider(providerID) && aihcli.SupportsNativeCLI(providerID) {
		stripped, escaped := stripNativeEscapeMarker(arguments)
		arguments = stripped
		if !escaped {
			rewritten, handled, verbErr := rewriteGoLaunchSessionVerb(ctx, providerID, arguments, runtime)
			if handled {
				if verbErr != nil {
					return verbErr
				}
				arguments = rewritten
			}
		}
	}
	return runProviderLaunch(ctx, providerID, arguments[1:], runtime)
}

// isRegisteredProvider 判断根命令位是否是 Provider 合同里的名字。
func isRegisteredProvider(providerID string) bool {
	_, found := lookupProviderDefinition(providerID)
	return found
}

// runProviderLaunch composes the same native/relay execution path for both the
// explicit escape and normal parsed commands; it never dispatches management verbs.
func runProviderLaunch(ctx context.Context, providerID string, arguments []string, runtime commandRuntime) error {
	// 启动/恢复前修复投影结构，避免宿主共享目录被外部删除后链接悬空。
	repairProviderProjectionTargets(providerID, runtime)
	if providerID == "codex" {
		if threadID, ok := codexResumeThreadID(append([]string{providerID}, arguments...)); ok {
			if handled, err := attachCodexTmuxIfRunning(ctx, runtime, threadID); handled {
				return err
			}
			if err := ensureCodexResumeAvailable(threadID, runtime); err != nil {
				return err
			}
		}
	}
	if !explicitPoolUnsupported(providerID, arguments) {
		if handled, err := maybeRunInTmux(ctx, runtime, providerID, append([]string{providerID}, arguments...)); handled {
			return err
		}
	}
	arguments, wantDesktop := stripDesktopFlag(arguments)
	// 显式 --desktop：任何声明了桌面客户端的 Provider 都走 open-app。
	if wantDesktop {
		if !providerHasDesktopClient(providerID) {
			return fmt.Errorf("%w: %s 没有桌面端；去掉 --desktop 用 CLI 启动", errInvalidCommand, providerID)
		}
		return runDesktopOnlyProviderLaunch(ctx, providerID, arguments, runtime)
	}
	// 没有原生 CLI 的桌面端 Provider：aih workbuddy [<id>] 直接请求本机 Server 打开 App。
	if !providerHasNativeCLI(providerID) {
		if len(arguments) == 0 || isDesktopAccountToken(arguments[0]) {
			return runDesktopOnlyProviderLaunch(ctx, providerID, arguments, runtime)
		}
		// relay/resume/fork 需要原生 CLI；之前会落到通用路径静默返回 0。
		if isDesktopUnsupportedVerb(arguments[0]) && !((arguments[0] == "relay" || arguments[0] == "pool") && providercli.UsesDesktopBundledRuntime(providerID)) {
			return fmt.Errorf("%w: %s 是桌面端，不支持 %s；用 aih %s [<id>] 打开 App",
				errInvalidCommand, providerID, arguments[0], providerID)
		}
	}
	// 环境变量缺失时回落到本地 config:server（显式值永远优先；远端不继承本机密钥）。
	runtime = withLocalGatewayDefaults(ctx, runtime)
	// 固定账号登录态已失效时，交互式提示重新登录；非交互直接失败。
	// 这一步必须在真正启动官方 CLI 之前，避免带着 401 token 打开 TUI。
	proceed, err := promptPinnedAccountReauth(ctx, providerID, arguments, runtime)
	if err != nil {
		return err
	}
	if !proceed {
		return nil
	}
	baseURL := lookupOrDefault(runtime.lookupEnv, "AIH_SERVER_BASE_URL", defaultGatewayBaseURL)
	clientKey := lookupOrDefault(runtime.lookupEnv, "AIH_SERVER_API_KEY", "")
	managementKey := lookupOrDefault(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY", "")
	if catalog, catalogErr := providers.NewCatalog(providers.BuiltinManifest()); catalogErr == nil {
		if intent, intentErr := providerlaunch.ParseLaunchIntent(catalog, providerID, arguments); intentErr == nil &&
			intent.Mode() == providerlaunch.LaunchModeGatewayRelay &&
			intent.HasPinnedAccount() &&
			intent.RelayProviderID() != intent.ClientProviderID() {
			rewritten, aliasErr := resolveHarnessAliasArgs(ctx, runtime.managementAPI, baseURL, managementKey, intent.RelayProviderID(), arguments)
			if aliasErr != nil {
				return aliasErr
			}
			arguments = rewritten
		}
	}
	// 不根据“最近会话”猜测要续聊哪一段：同一目录可能同时有多个会话。
	// 不向 CLI 参数注入任何续聊提示词；resume 启动后只通过本地协议恢复
	// 被暂停的 active goal。
	needsNativeStore := commandNeedsNativeStore(providerID, arguments)
	// 网关档也需要数据根：CodeBuddy 家族的 models.json 投影落在
	// <aiHome>/run/codebuddy-gateway，不能等 Native Direct 分支才解析。
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	var claudePreflight providercli.ClaudePreflight
	if providerID == "claude" && aiHomeDir != "" {
		claudePreflight = resolveClaudePreflight(ctx, runtime, aiHomeDir)
	}
	var gatewayAccounts providerlaunch.GatewayAccountResolver
	if !needsNativeStore {
		gatewayAccounts, err = newManagementGatewayAccountResolver(
			runtime.managementAPI,
			baseURL,
			managementKey,
		)
		if err != nil {
			return fmt.Errorf("初始化远端 Gateway 账号解析器失败: %w", err)
		}
	}
	instanceID, finishCLIRecord := recordProviderCLI(aiHomeDir, providerID)
	app, err := runtime.newApp(ctx, aihcli.Options{
		AIHomeDir:       aiHomeDir,
		GatewayAccounts: gatewayAccounts,
		Stdin:           runtime.stdin,
		Stdout:          runtime.stdout,
		Stderr:          runtime.stderr,
		ClaudePreflight: claudePreflight,
		// Codex 偏好属于宿主用户：投影 HOME 下也读写宿主 ~/.codex。
		CodexHomeDir: sharedCodexHomeDir(runtime),
		// 账号启动的 Codex TUI 与原生 codex 一样经 AIH app-server（/resume 范围）。
		CodexLocalAppServer: newCodexAccountAppServerStarter(runtime.stderr),
		LoginAccount:        providerLaunchLoginHook(providerID, runtime),
		OnRouteResolved: func(fact aihcli.LaunchRouteFact) {
			if aiHomeDir == "" {
				return
			}
			if instanceID != "" {
				_ = appsessions.New(aiHomeDir).UpdateRoute(instanceID, appsessions.RoutePatch{
					AccountRef:  fact.AccountRef,
					LaunchMode:  fact.LaunchMode,
					EgressMode:  fact.EgressMode,
					EgressLabel: fact.EgressLabel,
					RelayURL:    fact.RelayURL,
					ProxyURL:    fact.ProxyURL,
				})
			}
			if dbPath, dbErr := appstate.DatabasePath(aiHomeDir); dbErr == nil && dbPath != "" {
				cat := nettrace.CategoryNativeCLI
				if fact.LaunchMode == "relay" {
					cat = nettrace.CategoryRelay
				}
				targetHost := fact.RelayURL
				if targetHost == "" {
					targetHost = fact.Provider + " (native)"
				}
				_ = nettrace.RecordSync(context.Background(), dbPath, nettrace.TraceRecord{
					TimestampMS:   time.Now().UnixMilli(),
					StartedAtMS:   time.Now().UnixMilli(),
					Category:      cat,
					Provider:      fact.Provider,
					AccountRef:    fact.AccountRef,
					Method:        "LAUNCH",
					TargetHost:    targetHost,
					Endpoint:      "cli:" + fact.LaunchMode,
					Transport:     "cli",
					EgressMode:    fact.EgressMode,
					EgressProxy:   fact.ProxyURL,
					HostRouteHint: fact.EgressLabel,
					StatusCode:    0,
				})
			}
		},
	})
	if err != nil {
		finishCLIRecord()
		return fmt.Errorf("初始化 Go CLI 失败: %w", err)
	}
	// 家族交互式启动：先把当前终端切到该 Provider 的 Profile/标题（与 Node 的
	// prepareCurrentTerminalProviderIcon 同语义）。非 TTY 自动跳过。
	if codebuddyfamilystorage.IsFamilyProvider(providerID) {
		prepareFamilyTerminalIcon(runtime, providerID)
	}
	gateway := aihcli.GatewayConfig{
		BaseURL:   baseURL,
		ClientKey: clientKey,
	}
	stopTitle := func() {}
	if !sessionevents.HasAccountSwitchObserver(ctx) && strings.TrimSpace(os.Getenv("AIH_TMUX_WRAPPED")) == "" && providerTerminalTitleEnabled(runtime) {
		switchEvents := make(chan sessionevents.AccountSwitch, 16)
		ctx = sessionevents.WithAccountSwitchObserver(ctx, func(event sessionevents.AccountSwitch) {
			select {
			case switchEvents <- event:
			default:
			}
		})
		hostHome := readEnv(runtime.lookupEnv, "AIH_HOST_HOME")
		if strings.TrimSpace(hostHome) == "" {
			hostHome, _ = runtime.userHomeDir()
		}
		projectPath, _ := os.Getwd()
		accountRef, accountID := tmuxPinnedAccount(ctx, runtime, providerID, append([]string{providerID}, arguments...))
		accountIDText := ""
		if accountID > 0 {
			accountIDText = strconv.FormatInt(accountID, 10)
		}
		gatewayMode := true
		if catalog, catalogErr := providers.NewCatalog(providers.BuiltinManifest()); catalogErr == nil {
			if intent, intentErr := providerlaunch.ParseLaunchIntent(catalog, providerID, arguments); intentErr == nil {
				gatewayMode = intent.ExplicitGateway()
			}
		}
		correlationID, restoreTitleEnv := prepareNonTmuxTitleCorrelation()
		defer restoreTitleEnv()
		stopTitle = startProviderTerminalTitle(ctx, providerTitleOptions{
			SwitchEvents:  switchEvents,
			Home:          aiHomeDir,
			HostHome:      hostHome,
			Provider:      providerID,
			ProjectPath:   projectPath,
			AccountRef:    accountRef,
			AccountID:     accountIDText,
			CorrelationID: correlationID,
			Gateway:       gatewayMode,
			Arguments:     arguments,
			Stdout:        runtime.stdout,
			BaseURL:       baseURL,
			ManagementKey: managementKey,
		})
	}
	defer stopTitle()
	hostHome := readEnv(runtime.lookupEnv, "AIH_HOST_HOME")
	if strings.TrimSpace(hostHome) == "" {
		hostHome, _ = runtime.userHomeDir()
	}
	stopFamilyGoalResume := startFamilyGoalAutoResume(ctx, providerID, arguments, aiHomeDir, hostHome)
	runErr := app.Run(ctx, providerID, arguments, gateway)
	stopFamilyGoalResume()
	finishCLIRecord()
	closeErr := app.Close()
	return errors.Join(runErr, closeErr)
}

// recordProviderCLI registers the running aih process as a manual CLI session
// in the app ledger. The provider CLI runs inside this process tree; killing
// the recorded PID from the desk ends the session.
func recordProviderCLI(aiHomeDir, providerID string) (string, func()) {
	home := strings.TrimSpace(aiHomeDir)
	providerID = strings.TrimSpace(providerID)
	if home == "" || providerID == "" {
		return "", func() {}
	}
	store := appsessions.New(home)
	pid := os.Getpid()
	instance, err := store.Add(context.Background(), appsessions.Instance{
		AppID:       providerID,
		Name:        providerID + " CLI",
		Kind:        "cli",
		ProfileDir:  "provider-cli:" + providerID + ":" + strconv.Itoa(pid),
		PIDs:        []int{pid},
		Live:        true,
		Status:      appsessions.StatusRunning,
		StartedAtMs: time.Now().UnixMilli(),
		Manual:      true,
	})
	if err != nil {
		return "", func() {}
	}
	return instance.ID, func() { _ = store.MarkExited(instance.ID) }
}

func isNumericAccountToken(value string) bool {
	return providercli.IsNumericAccountToken(value)
}

// commandNeedsNativeStore 使用同一套 LaunchIntent 解析，避免命令入口重新猜测模式。
func commandNeedsNativeStore(providerID string, arguments []string) bool {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return true
	}
	intent, err := providerlaunch.ParseLaunchIntent(catalog, providerID, arguments)
	if err != nil {
		return true
	}
	// 裸启动会由 App 解析为 Native Direct 账号模式，不是网关请求。
	return intent.Mode() == providerlaunch.LaunchModeNativeDirect ||
		(intent.Mode() == providerlaunch.LaunchModeGatewayRelay && !intent.ExplicitGateway())
}

// explicitPoolUnsupported 报告显式 pool/relay 请求是否不该进入 tmux 包装：
// Provider 合同未声明网关档（不支持 BYOK/pool）时，交由 App 原地提示并短路阻断。
func explicitPoolUnsupported(providerID string, arguments []string) bool {
	if len(arguments) == 0 {
		return false
	}
	token := strings.ToLower(strings.TrimSpace(arguments[0]))
	if token != "pool" && token != "relay" {
		return false
	}
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return false
	}
	return !catalog.Supports(providerID, providers.CapabilityGatewayProfile)
}

// resolveAIHomeDir 复用全局 AIH_HOME_DIR；当未显式指定且处于账号投影 HOME 时穿透回宿主 .ai_home。
// Go 侧只认规范名字，不提供 AIH_HOME / AI_HOME 别名 fallback。
func resolveAIHomeDir(runtime commandRuntime) (string, error) {
	absolute, err := projectedhome.ResolveAIHome(runtime.lookupEnv, runtime.userHomeDir)
	if err != nil || strings.TrimSpace(absolute) == "" {
		return "", errInvalidCommand
	}
	return absolute, nil
}

// lookupOrDefault 保留敏感环境原值，让下层严格校验空白和控制字符。
func lookupOrDefault(
	lookupEnv func(string) (string, bool),
	name string,
	fallback string,
) string {
	value, found := lookupEnv(name)
	if !found {
		return fallback
	}
	return value
}

// isRootHelp 只识别 aih 根帮助，不吞掉 Provider 自身的 --help。
func isRootHelp(argument string) bool {
	return argument == "-h" || argument == "--help"
}

// providerHelpSupported 报告 aih help <provider> 是否有专用帮助文本。
// CLI 四支（codex/claude/codebuddy 家族）与纯桌面端 Provider 有；其它已注册
// Provider（gemini / agy / qoder …）没有，走非法命令分支，避免打印成 Codex 用法。
func providerHelpSupported(providerID string) bool {
	if isCLIProvider(providerID) {
		return true
	}
	return isRegisteredProvider(providerID) && !providerHasNativeCLI(providerID)
}

// isCLIProvider 报告本 CLI 是否为该 Provider 提供「官方客户端命令」。
//
// 这是一个比「Provider 是否存在」更窄的问题：它同时要求该 Provider 有原生客户端
// 启动路径与可打印的用法/帮助文本，因此只列 codex / claude / codebuddy 家族。
// 判断「Provider 是否存在、服务端是否认识」请用 isKnownProvider（按 Provider
// 合同 Catalog 判定），不要把本函数当存在性检查用——那样会让服务端支持的
// Provider（如 gemini）在 CLI 侧被先一步判成非法。
func isCLIProvider(providerID string) bool {
	return providerID == "codex" || providerID == "claude" ||
		codebuddyfamilystorage.IsFamilyProvider(providerID)
}

// writeUsage 说明当前已实现的双模式命令和共享状态约束。
func writeUsage(output io.Writer) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "一级命令:")
	writeRootHelpSection(output, false)
	_, _ = fmt.Fprintln(output, "Provider:")
	writeRootHelpSection(output, true)
	_, _ = fmt.Fprintln(output, "完整手册: aih man（可搜索；含子命令、旗标与示例）")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "用法:")
	_, _ = fmt.Fprintln(output, "  aih <外部命令> [参数...] [--proxy[=选择器]]              # 默认自动代理：git pull、brew install、apt update 等")
	_, _ = fmt.Fprintln(output, "  aih exec [--proxy=选择器] -- <命令> [原生参数...]        # 同名命令或原样传递 --proxy；见 aih exec --help")
	_, _ = fmt.Fprintln(output, "  aih <provider> [provider_args...]                     # 自动选号（Native Direct）")
	_, _ = fmt.Fprintln(output, "  aih <provider> pool [provider_args...]                # AIH Server 网关账号池（BYOK）")
	_, _ = fmt.Fprintln(output, "  aih <codex|claude> relay [account_id] [provider_args...] # Gateway 同 Provider 固定账号")
	_, _ = fmt.Fprintln(output, "  aih <client> relay <provider> <account_id> [provider_args...] # Gateway 跨 Provider 固定账号")
	_, _ = fmt.Fprintln(output, "  aih <codex|claude> <account_id> [provider_args...]       # Native Direct")
	_, _ = fmt.Fprintln(output, "  aih <provider> models [accountID|accountRef] [--json]    # 只读目标 Server 模型目录")
	_, _ = fmt.Fprintln(output, "  aih <harness> models [accountRef] [--json]              # 只读 harness 可选模型")
	_, _ = fmt.Fprintln(output, "  aih provider models <provider> [accountID|accountRef] [--json]")
	_, _ = fmt.Fprintln(output, "  aih harness <id> models [--provider <p>] [--account <n|ref>] [--json]")
	_, _ = fmt.Fprintln(output, "  "+accountUsageLine())
	_, _ = fmt.Fprintln(output, "  aih plugin <command> [options]                         # 插件打包、信任根与启停")
	_, _ = fmt.Fprintln(output, "  aih network <command>                                  # 实验性节点身份、配对与连通探针")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "示例:")
	_, _ = fmt.Fprintln(output, "  aih codex relay claude 9 --model claude-opus-5")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "共享状态:")
	_, _ = fmt.Fprintln(output, "  Claude 继承官方 CLAUDE_CONFIG_DIR；Codex Gateway 继承官方 CODEX_HOME。")
	_, _ = fmt.Fprintln(output, "  Codex Native Direct 的 OAuth 账号使用账号级 CODEX_HOME（auth 私有），sessions/sqlite 仍共享宿主。")
	_, _ = fmt.Fprintln(output, "  AIH 不创建账号级 HOME；Native Direct 只读本地 AIH_HOME_DIR，Gateway Relay 只连接目标 Server。")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "环境变量:")
	_, _ = fmt.Fprintln(output, "  AIH_HOME_DIR")
	_, _ = fmt.Fprintf(output, "  AIH_SERVER_BASE_URL（默认 %s）\n", defaultGatewayBaseURL)
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_API_KEY（仅 Gateway 模式必需）")
	_, _ = fmt.Fprintln(output, "  AIH_SERVER_MANAGEMENT_KEY（账号管理和固定 Relay 数字别名解析必需）")
	_, _ = fmt.Fprintln(output, "  AIH_CODEX_BINARY / AIH_CLAUDE_BINARY（可选官方 CLI 路径）")
}

// writeRootHelpSection 打印一级命令（providers=false）或 Provider 列表（providers=true）。
func writeRootHelpSection(output io.Writer, providers bool) {
	const width = 24
	for _, entry := range completion.RootHelpEntries() {
		if entry.Provider != providers {
			continue
		}
		label := entry.Name
		if len(entry.Aliases) > 0 {
			label += " (" + strings.Join(entry.Aliases, ", ") + ")"
		}
		_, _ = fmt.Fprintf(output, "  %-*s %s\n", width, label, entry.Summary)
	}
}

// providerHasNativeCLI 报告 Provider 是否提供可启动的原生 CLI（workbuddy 等桌面端为 false）。
func providerHasNativeCLI(providerID string) bool {
	definition, found := lookupProviderDefinition(providerID)
	return found && definition.CLI != nil && definition.Clients.CLI
}

// writeProviderUsage 在打开数据库或连接 Server 前说明 AIH 模式边界。
func writeProviderUsage(output io.Writer, providerID string) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "只读状态与历史:")
	if providerID == "codex" {
		_, _ = fmt.Fprintln(output, "  aih codex default [--json]     # 本机宿主默认：原生账号 / AIH Server 网关")
	} else {
		_, _ = fmt.Fprintf(output, "  aih %s default                # 目标 Server 默认账号\n", providerID)
	}
	_, _ = fmt.Fprintf(output, "  aih %s auto-switch status     # 全局自动换号状态\n", providerID)
	_, _ = fmt.Fprintf(output, "  aih %s sessions --history     # 当前项目历史会话\n", providerID)
	if providerID == "codex" {
		_, _ = fmt.Fprintln(output, "  aih codex mobile [--json]  # 本机 Codex App 绑定")
		_, _ = fmt.Fprintln(output, "  aih codex takeover <thread-id> [--force]  # 默认只检查占用")
	}
	_, _ = fmt.Fprintln(output)
	if providerID == "claude" {
		_, _ = fmt.Fprintln(output, "AIH Claude 用法:")
		_, _ = fmt.Fprintf(output, "  aih %s models [accountID|accountRef] [--json]  # 只读目标 Server 模型目录\n", providerID)
		_, _ = fmt.Fprintf(output, "  aih %s [<id>] --desktop                       # 打开 Claude 桌面端（同一账号单例）\n", providerID)
		_, _ = fmt.Fprintln(output, "  aih claude [claude_args...]                    # 自动选号（Native Direct）")
		_, _ = fmt.Fprintln(output, "  aih claude pool [claude_args...]               # Gateway 账号池（BYOK）")
		_, _ = fmt.Fprintln(output, "  aih claude relay <account_id> [claude_args...] # Gateway 固定账号")
		_, _ = fmt.Fprintln(output, "  aih claude <account_id> [claude_args...]       # Native Direct")
		_, _ = fmt.Fprintln(output)
		_, _ = fmt.Fprintln(output, "模式说明:")
		_, _ = fmt.Fprintln(output, "  Gateway 账号池按请求中的真实模型公平征召账号；Claude 官方客户端的 OAuth 走原生 Relay 保留客户端证明，")
		_, _ = fmt.Fprintln(output, "  其余凭据与跨协议客户端走 Canonical Adapter。")
		_, _ = fmt.Fprintln(output, "  Gateway 固定账号仍经 Server Relay，但不会失败换号。")
		_, _ = fmt.Fprintln(output, "  Native Direct 使用指定账号的原生 OAuth、API Key 或 Auth Token 直连上游。")
		_, _ = fmt.Fprintln(output)
		_, _ = fmt.Fprintln(output, "示例:")
		_, _ = fmt.Fprintln(output, "  aih claude --model claude-opus-5")
		_, _ = fmt.Fprintln(output, "  aih claude pool --model claude-opus-5")
		_, _ = fmt.Fprintln(output, "  aih claude --model-alias deepseek-flash # 本次会话任意模型经 Go Gateway 改写")
		_, _ = fmt.Fprintln(output, "  aih claude relay 9 --model claude-opus-5")
		_, _ = fmt.Fprintln(output, "  aih claude 9 --model claude-opus-5")
		_, _ = fmt.Fprintln(output, "  aih codex relay claude 9 --model claude-opus-5")
		_, _ = fmt.Fprintln(output)
		_, _ = fmt.Fprintln(output, "参数规则:")
		_, _ = fmt.Fprintln(output, "  AIH 模式/账号 token 必须放在前面；其后的参数原样交给官方 Claude CLI。")
		_, _ = fmt.Fprintln(output, "  查看官方 Claude CLI 参数请直接运行: claude --help")
		_, _ = fmt.Fprintln(output)
		_, _ = fmt.Fprintln(output, "共享状态:")
		_, _ = fmt.Fprintln(output, "  所有模式继承同一个 CLAUDE_CONFIG_DIR；AIH 不创建账号级 HOME，会话、信任和插件配置保持共享。")
		_, _ = fmt.Fprintln(output, "  Native Direct 读取本地 AIH_HOME_DIR；Gateway Relay 仅读取本机 Server 连接配置，固定数字别名由目标 Server 解析。")
		return
	}

	if codebuddyfamilystorage.IsFamilyProvider(providerID) {
		if !providerHasNativeCLI(providerID) {
			_, _ = fmt.Fprintf(output, "AIH %s 用法（桌面端）:\n", providerID)
			_, _ = fmt.Fprintf(output, "  aih %s models [accountID|accountRef] [--json]  # 只读目标 Server 模型目录\n", providerID)
			_, _ = fmt.Fprintf(output, "  aih %s [<id>]                                 # 打开桌面端（经本机 Server 投影账号）\n", providerID)
			_, _ = fmt.Fprintf(output, "  aih %s ls | usage [<id>] [--refresh]          # 账号列表与额度\n", providerID)
			_, _ = fmt.Fprintf(output, "  aih %s sessions [<id>] | resume [<id>]        # 持久会话\n", providerID)
			_, _ = fmt.Fprintf(output, "  aih %s login | detect | import | export       # 账号接入\n", providerID)
			_, _ = fmt.Fprintf(output, "  aih %s home [<id>] | delete <id> | set-default <id>\n", providerID)
			_, _ = fmt.Fprintln(output)
			_, _ = fmt.Fprintln(output, "说明:")
			_, _ = fmt.Fprintf(output, "  %s 没有独立发行的 CLI；aih %s [<id>] 会请求本机 Server 投影账号并打开 App。\n", providerID, providerID)
			if providercli.UsesDesktopBundledRuntime(providerID) {
				_, _ = fmt.Fprintf(output, "  aih %s pool [原生参数...]                     # 使用桌面内嵌 runtime 的 BYOK 网关账号池\n", providerID)
				_, _ = fmt.Fprintf(output, "  aih %s relay <provider> <id> [原生参数...]  # 使用桌面内嵌 runtime 的 BYOK 网关档\n", providerID)
			}
			_, _ = fmt.Fprintln(output, "  CLI 负责账号、额度与会话，不会为它创建账号级 HOME。")
			return
		}
		_, _ = fmt.Fprintf(output, "AIH %s 用法:\n", providerID)
		_, _ = fmt.Fprintf(output, "  aih %s models [accountID|accountRef] [--json]  # 只读目标 Server 模型目录\n", providerID)
		_, _ = fmt.Fprintf(output, "  aih %s [<id>] --desktop                      # 打开桌面端（同一账号单例）\n", providerID)
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" [原生参数...]                 # 自动择号启动（Native Direct）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" --dry-run [--model <m>]       # 预演自动选号概率排序（不启动）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" <id> [原生参数...]              # 指定账号启动（伪 HOME 投影）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" pool [原生参数...]               # AIH Server 网关账号池（BYOK，models.json 注入）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" relay [原生参数...]              # 兼容写法：AIH Server 网关档（models.json 注入）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" relay [<provider>] <id> ...      # 网关档固定账号 / 跨 Provider")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" resume [<id>] [原生参数...]      # 续接（无 id = 最近一段）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" sessions [<id>] [--all-projects]   # 列出受管持久会话")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" sessions --history [--limit N]   # 列出宿主会话历史")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" ls                              # 账号列表")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" usage [<id>] [--refresh]         # 额度（无 id = 全部账号）")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" home [<id>]                      # 投影路径诊断")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" version                         # 官方 CLI 版本")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" login                           # 原生 CLI 登录")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" detect                          # 扫描本机已登录账号")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" auto-switch on|off|status       # 全局自动换号")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" set-default <id> | unset-default")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" delete <id[,id...|start-end]...> | deleteall")
		_, _ = fmt.Fprintln(output, "  aih "+providerID+" terminal-icon [--install|--install-iterm2|--install-linux|--install-windows-terminal] [--all]")
		_, _ = fmt.Fprintln(output)
		_, _ = fmt.Fprintln(output, "说明:")
		_, _ = fmt.Fprintln(output, "  家族四支共用 codebuddy 二进制；账号边界由投影后的 HOME / CODEBUDDY_CONFIG_DIR 决定。")
		_, _ = fmt.Fprintln(output, "  裸 `aih "+providerID+"` 未指定账号时按健康度自动选一个账号（Native Direct）；")
		_, _ = fmt.Fprintln(output, "  `--dry-run` 只预演各账号概率与降级原因（运行中会话/429 降级，指定模型时该模型 429 概率为 0）；CodeBuddy 国际/国内站共享会话，合并同一预演池。")
		_, _ = fmt.Fprintln(output, "  只有显式 resume 才恢复会话：resume <id> 续指定会话；resume 不带 id 续最近一段；active goal 经本地协议恢复。")
		_, _ = fmt.Fprintln(output, "  `relay` 是独立的网关档：不注入任何 CodeBuddy 账号凭据，模型目录来自 AIH Server 的")
		_, _ = fmt.Fprintln(output, "  models.json 投影（<aiHome>/run/codebuddy-gateway），与账号档互不影响。")
		_, _ = fmt.Fprintln(output, "  会话/配置根通过共享链接回到宿主；fork 没有原生入口，aih 不猜参数。")
		return
	}

	_, _ = fmt.Fprintln(output, "AIH Codex 用法:")
	_, _ = fmt.Fprintf(output, "  aih %s models [accountID|accountRef] [--json]  # 只读目标 Server 模型目录\n", providerID)
	_, _ = fmt.Fprintln(output, "  aih codex [<id>] --desktop                            # 打开 ChatGPT / Codex 桌面端（同一账号单例）")
	_, _ = fmt.Fprintln(output, "  aih codex [codex_args...]                            # 自动选号（Native Direct）")
	_, _ = fmt.Fprintln(output, "  aih codex pool [codex_args...]                       # Gateway 账号池（BYOK）")
	_, _ = fmt.Fprintln(output, "  aih codex relay <account_id> [codex_args...]         # Gateway 固定账号")
	_, _ = fmt.Fprintln(output, "  aih codex relay <provider> <account_id> [codex_args...] # Gateway 跨 Provider 固定账号")
	_, _ = fmt.Fprintln(output, "  aih codex <account_id> [codex_args...]               # Native Direct")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "模式说明:")
	_, _ = fmt.Fprintln(output, "  Gateway 账号池按请求中的真实模型公平征召 Codex 账号。")
	_, _ = fmt.Fprintln(output, "  Gateway 固定账号仍经 Server Relay，但不会失败换号。")
	_, _ = fmt.Fprintln(output, "  跨 Provider 固定账号让 Codex 客户端使用其他 Provider 的账号：Codex 仍发 Responses 请求，")
	_, _ = fmt.Fprintln(output, "  Server 用 Canonical Adapter 转码到目标 Provider 的线协议，模型必须是该账号可用的真实模型。")
	_, _ = fmt.Fprintln(output, "  Native Direct 使用指定账号的原生 OAuth 或 API Key 直连上游。")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "示例:")
	_, _ = fmt.Fprintln(output, "  aih codex --model gpt-5.5")
	_, _ = fmt.Fprintln(output, "  aih codex pool --model gpt-5.5")
	_, _ = fmt.Fprintln(output, "  aih codex relay 1 --model gpt-5.5")
	_, _ = fmt.Fprintln(output, "  aih codex 1 --model gpt-5.5")
	_, _ = fmt.Fprintln(output, "  aih codex relay claude 9 --model claude-opus-5")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "参数规则:")
	_, _ = fmt.Fprintln(output, "  AIH 模式/账号 token 必须放在前面；其后的参数原样交给官方 Codex CLI。")
	_, _ = fmt.Fprintln(output, "  查看官方 Codex CLI 参数请直接运行: codex --help")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "共享状态:")
	_, _ = fmt.Fprintln(output, "  Gateway 模式继承同一个 CODEX_HOME；Native Direct 的 OAuth 账号使用账号级 CODEX_HOME，")
	_, _ = fmt.Fprintln(output, "  只有 auth.json/config.toml 私有，sessions、history、sqlite 和 harness 配置仍链接回宿主共享。")
	_, _ = fmt.Fprintln(output, "  API Key 账号与 Gateway 模式一样继承宿主 CODEX_HOME；AIH 不创建账号级 HOME。")
	_, _ = fmt.Fprintln(output, "  Native Direct 读取本地 AIH_HOME_DIR；Gateway Relay 不打开本地 AIH_HOME_DIR，固定数字别名由目标 Server 解析。")
}

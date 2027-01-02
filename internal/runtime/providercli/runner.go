// Package providercli 执行经过应用层校验的 Provider CLI 启动计划。
package providercli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	appprojection "github.com/madou1217/ai_home/application/accountprojection"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/runtime/pty"
	"github.com/madou1217/ai_home/internal/runtime/ptyhost"
)

var (
	// ErrInvalidRunnerOptions 表示 Runtime 缺少凭据刷新或终端 I/O。
	ErrInvalidRunnerOptions = errors.New("Provider CLI Runtime 配置无效")
	// ErrInvalidRunRequest 表示计划、参数或 Context 无效。
	ErrInvalidRunRequest = errors.New("Provider CLI Runtime 请求无效")
	// ErrUnsupportedRuntime 表示当前官方 CLI 不支持计划要求的安全运行形态。
	ErrUnsupportedRuntime = errors.New("Provider CLI Runtime 不受支持")
	// ErrProjectionUnavailable 表示计划要求账号投影，但 Runtime 没有装配投影执行器。
	ErrProjectionUnavailable = errors.New("Provider CLI 账号投影不可用")
	// ErrProjectionMismatch 表示实际策略形态与 Strategy 声明的隔离级别不一致。
	ErrProjectionMismatch = errors.New("Provider CLI 账号投影与策略不匹配")
)

// ZCodeGatewayModelEnv carries a validated relay model selection to the
// runtime. It is removed before the child process starts.
const ZCodeGatewayModelEnv = "AIH_ZCODE_GATEWAY_MODEL"

// projectionCaptureTimeout 限制退出后的凭据回写；用户 Ctrl+C 取消了启动 Context
// 时仍要回写，否则客户端刚续期的 refresh_token 会丢。
const projectionCaptureTimeout = 20 * time.Second

// CredentialRefresher 是常驻 OAuth Runtime 收到上游 401 后的最小应用端口。
type CredentialRefresher interface {
	ForceRefreshCredentialBinding(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (accountapp.CredentialBinding, error)
}

// Options 声明 Provider Runtime 的刷新端口和终端 I/O。
type Options struct {
	// Credentials 仅在 OAuth 上游明确 401 时执行强制刷新。
	Credentials CredentialRefresher
	// Stdin、Stdout、Stderr 原样连接官方 CLI。
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// HTTPClient 供 Claude OAuth/Gateway 本地代理转发流式请求。
	HTTPClient *http.Client
	// Interactive selects the PTY-backed direct process path for foreground TTY runs.
	Interactive bool
	PTYStarter  pty.Starter
	// Projection 执行账号级凭据文件投影；计划声明需要投影时必须提供。
	Projection appprojection.Provisioner
	// HostHomeDir 是投影共享链接指向的宿主家目录；为空时投影失败关闭。
	HostHomeDir string
	// AIHomeDir is the host data root for native launch receipts.
	AIHomeDir string
	// CodexHomeDir 是 Gateway 启动共享的 Codex 配置根（宿主 ~/.codex）；
	// 为空时不改写 CODEX_HOME。
	CodexHomeDir string
	// Platform 覆盖链接/路径的平台语义；为空按 runtime.GOOS。
	Platform string
	// PrepareNative applies provider launch intent after the final argv/env resolve.
	// Its release is held through foreground exit; nil preserves existing behavior.
	PrepareNative func(context.Context, string, string, []string, []string) ([]string, func(), error)
	// CodexLocalAppServer routes interactive account TUIs through the AIH
	// app-server (rewrite layer); nil keeps the direct launch.
	CodexLocalAppServer CodexLocalAppServerStarter
	// DiscoverBinary 用安装器认可的位置补充非 Codex CLI 的 PATH 解析；
	// 由组合根提供（工具箱目录事实），为空时保持纯 PATH 行为。
	DiscoverBinary func(providerID, binary string) string
	// ClaudePreflight 是 Claude 首屏检查决策；零值表示保留官方行为且不告警。
	ClaudePreflight ClaudePreflight
	// ProjectionCaptureInterval 覆盖运行中凭据轮询间隔（测试用）；零值使用 2s。
	ProjectionCaptureInterval time.Duration
	// AutoSwitchStore 提供本地账号候选、运行态与模型冷却；仅 CodeBuddy 家族与
	// Antigravity（agy）OAuth 原生直连且 auto-switch 开启时使用，nil 时保持原启动行为。
	AutoSwitchStore AutoSwitchStore
}

// Runner 是 LaunchPlan 到官方进程拓扑的唯一执行入口。
type Runner struct {
	credentials      CredentialRefresher
	stdin            io.Reader
	stdout           io.Writer
	stderr           io.Writer
	httpClient       *http.Client
	interactive      bool
	ptyStarter       pty.Starter
	projection       appprojection.Provisioner
	hostHomeDir      string
	aiHomeDir        string
	nativeRunID      string
	nativeRunAccount string
	codexHomeDir     string
	platform         string
	environ          func() []string
	binaries         binaryResolver
	processes        processFactory
	prepareNative    func(context.Context, string, string, []string, []string) ([]string, func(), error)
	// codexLocalAppServer 把账号启动的交互 TUI 接到 AIH app-server；nil 保持直接启动。
	codexLocalAppServer CodexLocalAppServerStarter
	claudePreflight     ClaudePreflight
	// projectionCaptureInterval 是运行中投影凭据的轮询间隔。
	projectionCaptureInterval time.Duration
	// autoSwitchStore 是 CodeBuddy 家族与 Antigravity（agy）自动换号的本地账号事实端口。
	autoSwitchStore AutoSwitchStore
	// extraEnv 是本次启动的额外环境（如权限合同的 CODEBUDDY_IS_SANDBOX）。
	// 由 RunWithOptions 通过浅拷贝注入，避免并发启动互相污染。
	extraEnv map[string]string
	// extraArgs 是本次启动的账号级覆盖参数（如 codex -c / claude --settings）。
	extraArgs []string
	// extraUnsetEnv 是本次启动需要清除的宿主环境（如 direct 出口要丢掉宿主代理）。
	extraUnsetEnv []string
	// outputTap 是本次启动的输出旁路回调；nil 表示不观察。
	outputTap func(string)
	// outputTapRequiresInput 为真时，交互式 TUI 必须等用户提交过模型消息后
	// 才允许输出旁路触发（避免把 resume 回放的旧限流文案记到当前账号）。
	outputTapRequiresInput bool
	// Inherit only the private Gemini directory lease, never credentials.
	inheritedFiles []*os.File
}

// NewRunner 创建只依赖标准库操作系统边界的生产 Runtime。
func NewRunner(options Options) (*Runner, error) {
	// Gateway 与静态 API Key 不需要本地凭据刷新器；OAuth Runtime 在真正刷新时再失败关闭。
	if options.Stdin == nil || options.Stdout == nil || options.Stderr == nil {
		return nil, ErrInvalidRunnerOptions
	}
	client := options.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	platform := options.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	resolver := defaultBinaryResolver()
	resolver.discover = options.DiscoverBinary
	resolver.hostHome = options.HostHomeDir
	// A launch must survive a broken selected installation: run the next
	// verified Codex and name the repair command instead of failing the session.
	resolver.recoverUnavailableSelection = true
	resolver.warn = func(message string) {
		_, _ = fmt.Fprintln(options.Stderr, message)
	}
	return &Runner{
		credentials:               options.Credentials,
		stdin:                     options.Stdin,
		stdout:                    options.Stdout,
		stderr:                    options.Stderr,
		httpClient:                client,
		interactive:               options.Interactive,
		ptyStarter:                options.PTYStarter,
		projection:                options.Projection,
		hostHomeDir:               options.HostHomeDir,
		aiHomeDir:                 options.AIHomeDir,
		codexHomeDir:              options.CodexHomeDir,
		platform:                  platform,
		environ:                   os.Environ,
		binaries:                  resolver,
		processes:                 execProcessFactory{},
		prepareNative:             options.PrepareNative,
		codexLocalAppServer:       options.CodexLocalAppServer,
		claudePreflight:           options.ClaudePreflight,
		projectionCaptureInterval: options.ProjectionCaptureInterval,
		autoSwitchStore:           options.AutoSwitchStore,
	}, nil
}

// RunOptions 是一次启动的额外事实。
type RunOptions struct {
	// ExtraEnv 叠加在 Strategy/投影环境之后；只作用于本次子进程。
	ExtraEnv map[string]string
	// UnsetEnv 在 ExtraEnv 之后清除宿主继承的环境变量（例如 direct 出口要
	// 丢掉宿主 HTTP(S)_PROXY）。
	UnsetEnv []string
	// ExtraArguments 是账号级覆盖参数；按子命令规则插在用户参数之前。
	ExtraArguments []string
	// OutputTap 旁路观察子进程输出（已去 ANSI）；用于识别上游限流等信号，不改变字节流。
	OutputTap func(string)
	// OutputTapRequiresInput 要求交互式 TUI 先由用户提交一条模型消息，输出旁路
	// 才开始识别限流信号；用于避免 resume 历史回放触发误报。
	OutputTapRequiresInput bool
}

// Run 执行一次官方 CLI；不附加额外环境。
func (runner *Runner) Run(
	ctx context.Context,
	plan providerlaunch.LaunchPlan,
	arguments []string,
) error {
	return runner.RunWithOptions(ctx, plan, arguments, RunOptions{})
}

// RunWithOptions 执行一次官方 CLI，并把本次启动的额外环境带进子进程。
func (runner *Runner) RunWithOptions(
	ctx context.Context,
	plan providerlaunch.LaunchPlan,
	arguments []string,
	options RunOptions,
) error {
	if runner == nil {
		return ErrInvalidRunRequest
	}
	if len(options.ExtraEnv) == 0 && len(options.UnsetEnv) == 0 && len(options.ExtraArguments) == 0 && options.OutputTap == nil {
		return runner.run(ctx, plan, arguments)
	}
	clone := *runner
	clone.extraEnv = make(map[string]string, len(options.ExtraEnv))
	for name, value := range options.ExtraEnv {
		clone.extraEnv[name] = value
	}
	clone.extraArgs = append([]string(nil), options.ExtraArguments...)
	clone.extraUnsetEnv = append([]string(nil), options.UnsetEnv...)
	clone.outputTap = options.OutputTap
	clone.outputTapRequiresInput = options.OutputTapRequiresInput
	return clone.run(ctx, plan, arguments)
}

// run 是 Run/RunWithOptions 的共同实现。
func (runner *Runner) run(
	ctx context.Context,
	plan providerlaunch.LaunchPlan,
	arguments []string,
) error {
	if runner == nil || ctx == nil || !plan.IsValid() {
		return ErrInvalidRunRequest
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch plan.Mode() {
	case providerlaunch.LaunchModeGatewayRelay:
		spec, ok := plan.Gateway()
		if !ok {
			return ErrInvalidRunRequest
		}
		if err := validateManagedArguments(spec.ClientProviderID(), arguments); err != nil {
			return err
		}
		overrides := runner.extraArgs
		runID := ""
		if spec.ClientProviderID() == "codex" {
			var err error
			runID, err = newAgentRunID()
			if err != nil {
				return err
			}
			overrides = append(append([]string(nil), overrides...), codexRunArguments(runID)...)
		}
		resolved, err := spec.ResolveArgumentsWithOverrides(arguments, overrides)
		if err != nil {
			return err
		}
		if spec.ClientProviderID() == "claude" {
			return runner.runClaudeGateway(ctx, spec, resolved)
		}
		if runID != "" {
			_, _ = fmt.Fprintf(runner.stderr, "[aih] agent run: %s (HTTP usage)\n", runID)
		}
		pinnedAccountRef := ""
		if accountRef, pinned := spec.PinnedAccount(); pinned {
			pinnedAccountRef = accountRef.String()
		}
		return runner.runDirect(
			ctx,
			spec.ClientProviderID(),
			pinnedAccountRef,
			spec.Binary(),
			resolved,
			spec.Environment(),
		)
	case providerlaunch.LaunchModeNativeDirect:
		spec, ok := plan.Native()
		if !ok {
			return ErrInvalidRunRequest
		}
		if err := validateManagedArguments(spec.ProviderID(), arguments); err != nil {
			return err
		}
		resolved, err := spec.ResolveArgumentsWithOverrides(arguments, runner.extraArgs)
		if err != nil {
			return err
		}
		runner = runner.withNativeRun(spec)
		switch spec.Runtime().Kind() {
		case providerlaunch.RuntimeKindDirectProcess:
			return runner.runNativeDirect(ctx, spec, resolved)
		case providerlaunch.RuntimeKindCodexExternalAuth:
			return runner.runCodexExternalAuth(ctx, spec, resolved)
		case providerlaunch.RuntimeKindClaudeOAuthProxy:
			return runner.runClaudeOAuthProxy(ctx, spec, resolved)
		default:
			return ErrUnsupportedRuntime
		}
	default:
		return ErrInvalidRunRequest
	}
}

// runDirect 以当前终端和共享 Provider 状态启动一个官方 CLI 子进程。
func (runner *Runner) runDirect(
	ctx context.Context,
	providerID string,
	pinnedAccountRef string,
	binary string,
	arguments []string,
	environment providerlaunch.EnvironmentPatch,
) error {
	launch, err := resolveLaunchBinary(providerID, binary, runner.hostHomeDir, runner.platform, runner.binaries.Resolve)
	if err != nil {
		return err
	}
	resolvedEnvironment := ApplyLaunchEnv(applyEnvironment(runner.environ(), environment), launch.Env)
	resolvedEnvironment, err = applyGatewayChatCompatibility(providerID, resolvedEnvironment)
	if err != nil {
		return err
	}
	resolvedEnvironment = applySharedCodexConfigRoot(providerID, runner.codexHomeDir, resolvedEnvironment)
	if providerID == "gemini" {
		var runID string
		resolvedEnvironment, runID, err = geminiRunEnvironment(resolvedEnvironment)
		if err != nil {
			return err
		}
		var release func()
		var lease *os.File
		resolvedEnvironment, release, lease, err = prepareGeminiGatewaySettings(resolvedEnvironment, runner.platform, runner.hostHomeDir)
		if err != nil {
			return err
		}
		defer release()
		_, _ = fmt.Fprintf(runner.stderr, "[aih] agent run: %s\n", runID)
		if lease != nil {
			clone := *runner
			clone.inheritedFiles = []*os.File{lease}
			runner = &clone
		}
	}
	resolvedEnvironment = runner.applyLaunchRuntimeEnv(providerID, resolvedEnvironment)
	if strings.EqualFold(strings.TrimSpace(providerID), "zcode") {
		if marker, _ := environmentValue(resolvedEnvironment, zcodeGatewayMarkerEnv); strings.TrimSpace(marker) == "1" {
			model := ""
			if runner.extraEnv != nil {
				model = strings.TrimSpace(runner.extraEnv[ZCodeGatewayModelEnv])
			}
			configuredEnvironment, cleanup, configErr := prepareZCodeGatewayPersonalConfig(resolvedEnvironment, model)
			if configErr != nil {
				return configErr
			}
			defer cleanup()
			resolvedEnvironment = configuredEnvironment
			// Do not expose the task-only model carrier or gateway carriers to
			// ZCode or its tools.
			clone := *runner
			clone.extraEnv = make(map[string]string, len(runner.extraEnv))
			for name, value := range runner.extraEnv {
				if name != ZCodeGatewayModelEnv {
					clone.extraEnv[name] = value
				}
			}
			if path, ok := environmentValue(configuredEnvironment, "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE"); ok {
				clone.extraEnv["ZCODE_PERSONAL_PROVIDER_CONFIG_FILE"] = path
			}
			runner = &clone
		}
	}
	routed, routedEnv, releaseRoute := runner.routeCodexTUI(ctx, providerID, pinnedAccountRef, launch.Path, arguments, resolvedEnvironment)
	if releaseRoute != nil {
		defer releaseRoute()
	}
	launchArguments := append(append([]string(nil), launch.PrefixArgs...), routed...)
	return runner.runPreparedProviderProcess(ctx, providerID, launch.Path, launchArguments, routedEnv)
}

// runNativeDirect 执行 Native Direct：需要凭据文件投影时先物化账号沙箱，
// 进程退出后（包括失败与取消）把客户端可能续期的凭据回写账号库。
func (runner *Runner) runNativeDirect(
	ctx context.Context,
	spec providerlaunch.LaunchSpec,
	arguments []string,
) error {
	launch, err := resolveLaunchBinary(spec.ProviderID(), spec.Binary(), runner.hostHomeDir, runner.platform, runner.binaries.Resolve)
	if err != nil {
		return err
	}
	path := launch.Path
	launchArguments := append(append([]string(nil), launch.PrefixArgs...), arguments...)
	environment := ApplyLaunchEnv(applyEnvironment(runner.environ(), spec.Environment()), launch.Env)
	// 进程标记：WebUI 运行态与宿主进程扫描靠这个变量把 CLI 归到账号；
	// 必须先清掉宿主继承值，再写入本次账号。
	environment = applyAccountRefEnvironment(environment, spec.AccountRef())
	projection := spec.Projection()
	if !projection.Required() {
		environment = runner.applyLaunchRuntimeEnv(spec.ProviderID(), environment)
		routed, routedEnv, release := runner.routeCodexTUI(ctx, spec.ProviderID(), spec.AccountRef().String(), path, arguments, environment)
		if release != nil {
			defer release()
		}
		launchArguments = append(append([]string(nil), launch.PrefixArgs...), routed...)
		return runner.runPreparedProviderProcess(ctx, spec.ProviderID(), path, launchArguments, routedEnv)
	}
	if runner.projection == nil || runner.hostHomeDir == "" {
		return ErrProjectionUnavailable
	}
	request := appprojection.Request{
		ProviderID:         spec.ProviderID(),
		AccountRef:         spec.AccountRef(),
		Credential:         spec.RevealCredential(),
		HostHomeDir:        runner.hostHomeDir,
		Platform:           runner.platform,
		Purpose:            appprojection.PurposeLaunch,
		ProjectionRequired: true,
	}
	result, err := runner.projection.Prepare(ctx, request)
	if err != nil {
		return err
	}
	// 策略漂移必须失败关闭：Strategy 以为在隔离配置根、策略却退回共享状态（或反向）
	// 时，凭据可能落到宿主原生目录。
	if string(result.Mode) != string(projection.Mode()) ||
		result.PolicyID != projection.PolicyID() {
		return fmt.Errorf(
			"%w: got mode=%s policy=%s, want mode=%s policy=%s",
			ErrProjectionMismatch,
			result.Mode,
			result.PolicyID,
			projection.Mode(),
			projection.PolicyID(),
		)
	}
	environment, err = applyProjectionEnvironment(environment, result)
	if err != nil {
		return err
	}
	// qoder/qodercn 的账号边界在启动参数上（合同声明 --config-dir）：投影根
	// 就绪后把本次账号的配置根注入 argv，不能落到宿主 ~/.qoder。
	arguments = applyConfigDirArgument(spec.ProviderID(), arguments, result.Root)
	// 账号投影与账号出口（HTTP_PROXY/HTTPS_PROXY/NO_PROXY）就绪后再接 app-server：
	// 后端 codex app-server 负责实际发往 api.openai.com 的请求，必须继承本次账号的
	// CODEX_HOME 与出口代理环境（含 direct 模式下清除宿主代理）。
	environment = runner.applyLaunchRuntimeEnv(spec.ProviderID(), environment)
	routed, routedEnv, releaseRoute := runner.routeCodexTUI(ctx, spec.ProviderID(), spec.AccountRef().String(), path, arguments, environment)
	if releaseRoute != nil {
		defer releaseRoute()
	}
	arguments, environment = routed, routedEnv
	launchArguments = append(append([]string(nil), launch.PrefixArgs...), arguments...)
	// 只有 CodeBuddy 家族与 Antigravity（agy）OAuth 原生直连且 auto-switch 开启时
	// 才启动透明代理；代理只改变上游账号身份，不重启 TUI，也不进入 Gateway/relay 路径。
	autoSwitch, autoSwitchErr := runner.newNativeAutoSwitch(ctx, spec, environment)
	if autoSwitchErr != nil {
		_, _ = fmt.Fprintf(runner.stderr, "[aih] 自动换号不可用: %v\n", autoSwitchErr)
		autoSwitch = nil
	}
	// CLI 运行期间实时采集客户端轮换的凭据；退出后的 Capture 仍保留，
	// 用于覆盖最后一次写入与停止 watcher 之间的窗口。
	stopWatcher := runner.startProjectionCaptureWatcher(ctx, request, result)
	runErr := runner.runNativeDirectProcess(ctx, spec.ProviderID(), path, launchArguments, environment, autoSwitch)
	stopWatcher()
	// 回写失败必须可见：它意味着账号库停留在旧一代，下一次启动可能拿到失效的
	// refresh_token。TUI 已经正常退出时把它当本次失败；TUI 自己失败时保留原
	// 退出码，并向宿主显式携带 CaptureFailed，不能仅打印后丢掉回写失败事实。
	captureErr := runner.captureProjection(ctx, request, result)
	if captureErr == nil {
		return runErr
	}
	if runErr != nil {
		_, _ = fmt.Fprintf(runner.stderr, "aih: 回写账号凭据失败: %v\n", captureErr)
	}
	return withCaptureFailure(runErr, captureErr)
}

// captureProjection 用不受启动取消影响的 Context 回写凭据：TUI 被 Ctrl+C
// 打断时客户端常常已经刷新过 auth.json，丢掉这次回写会让下次启动用旧 token。
func (runner *Runner) captureProjection(
	ctx context.Context,
	request appprojection.Request,
	result appprojection.Result,
) error {
	captureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), projectionCaptureTimeout)
	defer cancel()
	return runner.projection.Capture(captureCtx, request, result)
}

// runProviderProcess 是所有官方 CLI 前台进程的唯一入口：
//   - 真终端 + ptyStarter 可用 → 走 ptyhost（raw mode / resize / 退出码）；
//   - 脚本、管道、测试 → 普通 exec，保持 stdout/stderr 分离。
//
// 代理/OAuth 路径只负责旁路服务；TUI 进程必须同样走这里，不能各自 io.Copy。
// applyLaunchRuntimeEnv 统一应用 Provider 配置根、本次启动的额外环境（权限/账号出口/覆盖）
// 以及 direct/tun 模式的宿主代理清除，并为 Codex 补全环回地址的 NO_PROXY 绕过。
// 幂等：必须在 routeCodexTUI 启动后端 app-server 前与最终前台进程启动前都保持一致。
func (runner *Runner) applyLaunchRuntimeEnv(providerID string, environment []string) []string {
	environment = applyProviderConfigRoot(providerID, runner.hostHomeDir, environment)
	environment = applyZcodePersonalProviderEnv(providerID, environment)
	environment = runner.applyGatewayCollabEnv(environment)
	if len(runner.extraEnv) > 0 {
		if patch, err := providerlaunch.NewEnvironmentPatch(runner.extraEnv, nil); err == nil {
			environment = applyEnvironment(environment, patch)
		}
	}
	// 清除必须发生在设置之后：direct 出口要覆盖 Strategy/投影/用户参数之后
	// 仍残留的宿主代理变量。
	if len(runner.extraUnsetEnv) > 0 {
		if patch, err := providerlaunch.NewEnvironmentPatch(nil, runner.extraUnsetEnv); err == nil {
			environment = applyEnvironment(environment, patch)
		}
	}
	if strings.EqualFold(strings.TrimSpace(providerID), "codex") {
		environment = ensureCodexLoopbackProxyBypass(environment)
	}
	environment = applyProviderClipboardEnv(providerID, environment)
	return environment
}

func (runner *Runner) runProviderProcess(
	ctx context.Context,
	providerID string,
	path string,
	arguments []string,
	environment []string,
) error {
	var tap *outputTap
	if runner.outputTap != nil {
		interactivePTY := runner.interactive && runner.ptyStarter != nil
		tap = &outputTap{
			tap:                runner.outputTap,
			requiresModelInput: runner.outputTapRequiresInput && interactivePTY,
		}
		clone := *runner
		clone.stdout = newOutputTapWriter(runner.stdout, tap)
		clone.stderr = newOutputTapWriter(runner.stderr, tap)
		runner = &clone
	}
	environment = runner.applyLaunchRuntimeEnv(providerID, environment)
	environment = runner.nativeRunEnvironment(environment)
	ensureCodebuddyImagePasteHook(providerID, environment)
	ensureCodebuddySessionUsageHooks(providerID, environment)
	if strings.EqualFold(strings.TrimSpace(providerID), "claude") {
		runner.applyClaudePreflight()
	}
	if runner.interactive && runner.ptyStarter != nil {
		var wrap func(io.Writer) io.Writer
		if bridge := newProviderClipboardInput(ctx, providerID, runtime.GOOS, runner.environ(), environment, runner.stdout, runner.stderr); bridge != nil {
			defer bridge.Close()
			wrap = bridge.Wrap
		}
		if tap != nil && tap.requiresModelInput {
			base := wrap
			wrap = func(writer io.Writer) io.Writer {
				if base != nil {
					writer = base(writer)
				}
				return tap.inputWriter(writer)
			}
		}
		return runner.runInteractiveDirectWithInput(ctx, path, arguments, environment, wrap)
	}
	process, err := runner.processes.Start(ctx, processSpec{
		path:       path,
		extraFiles: runner.inheritedFiles,
		args:       append([]string(nil), arguments...),
		env:        append([]string(nil), environment...),
		stdin:      runner.stdin,
		stdout:     runner.stdout,
		stderr:     runner.stderr,
	})
	if err != nil {
		return err
	}
	return process.Wait()
}

func (runner *Runner) runInteractiveDirect(
	ctx context.Context,
	path string,
	arguments []string,
	environment []string,
) error {
	return runner.runInteractiveDirectWithInput(ctx, path, arguments, environment, nil)
}

func (runner *Runner) runInteractiveDirectWithInput(
	ctx context.Context,
	path string,
	arguments []string,
	environment []string,
	wrap func(io.Writer) io.Writer,
) error {
	if runner == nil || runner.ptyStarter == nil || ctx == nil || path == "" {
		return ErrInvalidRunRequest
	}
	_, err := ptyhost.Run(ctx, ptyhost.Config{
		Path: path, Args: arguments, Env: environment,
		Stdin: runner.stdin, Stdout: runner.stdout, Starter: runner.ptyStarter,
		WrapInputWriter: wrap,
		ExtraFiles:      runner.inheritedFiles,
	})
	return err
}

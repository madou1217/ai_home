package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	"github.com/madou1217/ai_home/internal/runtime/codexhistoryscope"
	"github.com/madou1217/ai_home/internal/runtime/memtune"
	"github.com/madou1217/ai_home/internal/runtime/nativeterminal"
	"github.com/madou1217/ai_home/internal/runtime/termtext"
	"github.com/madou1217/ai_home/internal/runtime/titlehost"
)

// silentExit 是前台 TUI 透传退出码的窄合同：不打印 aih 自身错误，只保留子进程退出码。
type silentExit interface {
	ExitCode() int
	SilentExit()
}

// runCLI 是测试可替换的根命令入口；生产路径固定为 run。
var runCLI = run

// main 为 Go CLI 建立可取消进程生命周期并统一输出根错误。
func main() {
	if err := sqlitemutex.EnsureInstalled(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "[aih] SQLite 进程内互斥锁未生效: %v\n", err)
		os.Exit(1)
	}
	memtune.ApplyCLIDefaults()
	if len(os.Args) > 1 && os.Args[1] == tmuxPaneCommand {
		os.Exit(runTmuxPane(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == tmuxStatusCommand {
		os.Exit(runTmuxStatus(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == tmuxStatusCopyCommand {
		os.Exit(runTmuxStatusCopy(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == tmuxStatusSelectCommand {
		os.Exit(runTmuxStatusSelect(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == titlehost.Command {
		os.Exit(runTitleRenderer(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == switchPopupSubcommand {
		os.Exit(runSwitchPopupSubcommand(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == switchPopupOpenSubcommand {
		os.Exit(runSwitchPopupOpenSubcommand(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == switchMonitorSubcommand {
		os.Exit(runSwitchMonitorSubcommand(os.Args[2:]))
	}
	os.Exit(runMainArgs(os.Args[1:]))
}

// runMainArgs 执行完整的 CLI 入口预处理与分发并返回退出码，不直接调用 os.Exit。
// 同时供 main() 与同进程内运行的 runTmuxPane 复用，避免 tmux 面板再次 fork 第二个 aih-go 进程。
func runMainArgs(args []string) (exitCode int) {
	if isNativeVersionArgs(args) {
		if err := writeNativeCLIVersion(termtext.WrapWriter(os.Stdout)); err != nil {
			_, _ = fmt.Fprintln(termtext.WrapWriter(os.Stderr), "aih:", err)
			return 1
		}
		return 0
	}
	runtime := defaultCommandRuntime()
	runtime.activity = startCommandActivity(args, runtime)
	defer func() { runtime.activity.finish(exitCode) }()
	runtime = withCommandActivityHTTP(runtime)
	// Discovery must not read account configuration or bootstrap management
	// credentials. A selected foreground command starts its normal entry path.
	if len(args) == 0 || len(args) == 1 && isRootHelp(args[0]) {
		return execute(args, runtime)
	}
	// 旧 Node 入口会为动作命令注入管理密钥；Go 命令直接读同一份 config:server，
	// 显式环境变量优先，保证迁移后的命令不需要额外的宿主包装。
	// 补全入口是最热的 shell 路径，必须在任何数据库访问之前分流。
	if isCompletionEntry(args) || (len(args) > 0 && args[0] == "uninstall") {
		return execute(args, runtime)
	}
	// 外部注册表 MCP 的 stdio 前缀代理：与补全一样是热路径，不读数据库。
	if len(args) > 0 && args[0] == "__mcp-prefixed" {
		return runPrefixedMCPEntry(args[1:])
	}
	// Local collaboration uses membership credentials only. Do not bootstrap
	// Management Key or account selection in these subprocesses.
	if len(args) > 0 && args[0] == "collab" {
		return runLocalCollabEntry(args[1:])
	}
	// 外部命令不用账号启动链，尤其不能把本机管理密钥注入第三方工具。
	// `aih agy session ...` is an AIH management command. Route it before the
	// generic external-command shorthand, which also recognizes `agy` as a
	// provider executable and would otherwise consume the session subcommand.
	if len(args) > 1 && args[0] == "agy" && args[1] == "session" {
		adoptSudoUserHome(os.Getenv, os.Setenv)
		ensureManagementKeyEnv()
		return execute(args, runtime)
	}
	if code, handled := externalCommandEntry(args); handled {
		return code
	}
	adoptSudoUserHome(os.Getenv, os.Setenv)
	ensureManagementKeyEnv()
	if len(args) > 0 && (args[0] == "codex" || args[0] == "claude") {
		if handled, code := maybePrintMCPStatus(args[0], args[1:]); handled {
			return code
		}
	}
	if len(args) > 0 && args[0] == "codex" {
		kept, err := applyCodexMCPFlags(args[1:])
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
			return 1
		}
		// --history-scope 是 AIH 的单次启动参数：剥离后经环境变量交给启动器
		// （tmux 面板通过 env 前缀继承），不进入官方 codex argv。
		kept, scope, err := extractHistoryScopeFlag(kept)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
			return 1
		}
		if scope != "" {
			_ = os.Setenv(codexhistoryscope.EnvOverride, string(scope))
		}
		args = append([]string{"codex"}, kept...)
	}
	if len(args) > 0 && args[0] == "claude" {
		kept, err := applyClaudeMCPFlags(args[1:])
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
			return 1
		}
		args = append([]string{"claude"}, kept...)
	}
	// `aih opencode pool|relay`：opencode 作为本机网关客户端启动（可选固定账号）。
	if len(args) >= 2 && args[0] == "opencode" && (args[1] == "relay" || args[1] == "pool") {
		return runOpenCodeRelay(args[2:])
	}
	// `aih opencode test`：多账号并行测试（relay 网关 + 隔离 CLI）。
	if len(args) >= 2 && args[0] == "opencode" && args[1] == "test" {
		return runOpenCodeAccountTest(args[2:])
	}
	// 裸启动（aih <provider>）先按健康度挑一个账号；挑不到时交给 Go 的默认账号解析。
	if rewritten, ok, err := resolveBareLaunchArgs(args); err != nil {
		if errors.Is(err, errBareLaunchPreviewed) {
			return 0
		}
		return 2
	} else if ok {
		return execute(rewritten, runtime)
	}
	return execute(args, runtime)
}

// isCompletionEntry 判断是否为补全协议的内部入口。这些入口必须在
// ensureManagementKeyEnv / 裸启动解析之前分流：TAB 补全不能先开数据库。
func isCompletionEntry(arguments []string) bool {
	if len(arguments) == 0 {
		return false
	}
	switch arguments[0] {
	case "__complete", "__suggest", "__learn":
		return true
	default:
		return false
	}
}

// execute 执行一次 CLI，并把 SIGINT/SIGTERM 的 shell 退出码透传出去。
//
// NotifyContext 只负责取消；单独留一份信号通道，保证 Ctrl+C/SIGTERM 的退出码
// 不被 context.Canceled 吞成 0/1。
func execute(args []string, runtime commandRuntime) int {
	applyCommandTerminalTitle(args, runtime)
	// Codex takeover is a read/terminate management action. Handle it before
	// resume and provider launch dispatch so it cannot be parsed as prompt text.
	if len(args) >= 2 && args[0] == "codex" && args[1] == "takeover" {
		if err := runCodexTakeover(args[2:], runtime); err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	// Node 启动链的构件库私有管道：必须在任何数据库/账号解析之前分流。
	if handled, err := runArtifactEnsure(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	// summary/usage/export/import/ls/resume 与 server 系列命令在 Go 处理；其余顶层命令仍交回 Node。
	if handled, err := runEffortBinding(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runSummaryAlias(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runUsage(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runRootImport(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runRootExport(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runRootLS(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runResume(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runWorkspaceCommand(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runAGYCommand(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runRemoteCommand(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runBenchCommand(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "doctor" {
		return executeWithSignals(args, runtime, func(ctx context.Context, args []string, runtime commandRuntime) error {
			_, err := runDoctorCommand(ctx, args, runtime)
			return err
		})
	}
	// server sync-codex、serve、env、profiles、config 与生命周期在 Go 处理；其余 server 子命令仍交回 Node。
	if handled, err := runServerSyncCodex(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runServerServe(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runServerEnv(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runServerProfiles(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runServerConfig(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			clearTerminalActivityLine()
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runStatuslineCommand(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runServerLifecycle(context.Background(), args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	// autostart 安装已迁到 Go，注册在通用 server 兜底之前。
	if handled, err := runServerAutostart(context.Background(), args, runtime); handled {
		if err != nil {
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	if handled, err := runServerFallback(args, runtime); handled {
		if err != nil {
			var silent silentExit
			if errors.As(err, &silent) {
				return silent.ExitCode()
			}
			_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
			return 1
		}
		return 0
	}
	// Native terminal supervision owns its own signal/capture/drain order. Keep
	// this adapter thin and leave provider dispatch in the shared runCLI entry.
	if len(args) > 0 && args[0] == nativeterminal.Command {
		return nativeterminal.Execute(args[1:], nativeterminal.Runtime{
			Stdin: runtime.stdin, Stdout: runtime.stdout, Stderr: runtime.stderr,
			RunCLI: func(ctx context.Context, arguments []string) error { return runCLI(ctx, arguments, runtime) },
		})
	}
	return executeWithSignals(args, runtime, runCLI)
}

func executeWithSignals(args []string, runtime commandRuntime, dispatch func(context.Context, []string, commandRuntime) error) int {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
		syscall.SIGHUP,
	)
	defer stop()
	signalCh := make(chan os.Signal, 2)
	signal.Notify(signalCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signalCh)

	err := dispatch(ctx, args, runtime)
	select {
	case received := <-signalCh:
		// Managed owners must report actual finalization errors instead of hiding
		// them behind a handled signal. Successful Fabric owners retain the
		// conventional signal code; clipboard resident policy stays unchanged.
		if ((received == os.Interrupt || received == syscall.SIGTERM) && isClipboardResidentRun(args)) || isManagedOwnerFailure(err) {
			break
		}
		switch received {
		case os.Interrupt:
			return 130
		case syscall.SIGHUP:
			return 129
		default:
			return 143
		}
	default:
	}
	if err != nil {
		var silent silentExit
		if errors.As(err, &silent) {
			return silent.ExitCode()
		}
		clearTerminalActivityLine()
		_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
		return 1
	}
	return 0
}

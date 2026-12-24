package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
	"github.com/madou1217/ai_home/internal/runtime/codexappconfig"
	"github.com/madou1217/ai_home/internal/runtime/codexappserverws"
	"github.com/madou1217/ai_home/internal/runtime/codexexecintent"
	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
	"github.com/madou1217/ai_home/internal/runtime/codexstatepage"
)

// runCodexDefaultCLI 接管非交互 codex 子命令：默认账号环境、配置自愈、
// 启动策略/provider 参数，然后直接 exec 上游。交互式 TUI 仍走 Node 的
// local app-server 路径。
func runCodexDefaultCLI(ctx context.Context, args []string, runtime commandRuntime) error {
	upstream := ""
	interactive := false
	separator := -1
	for index := 0; index < len(args); index++ {
		switch {
		case args[index] == "--interactive":
			interactive = true
		case args[index] == "--":
			separator = index
			index = len(args)
		case args[index] == "--upstream":
			if index+1 >= len(args) {
				return errors.New("codex_default_cli_arguments_invalid")
			}
			upstream = strings.TrimSpace(args[index+1])
			index++
		case strings.HasPrefix(args[index], "--upstream="):
			upstream = strings.TrimSpace(strings.TrimPrefix(args[index], "--upstream="))
		case args[index] == "--state-file":
			index++
		case strings.HasPrefix(args[index], "--state-file="):
		}
	}
	if upstream == "" || separator < 0 {
		return errors.New("codex_default_cli_arguments_invalid")
	}
	forwardArgs := append([]string{}, args[separator+1:]...)
	if err := ctx.Err(); err != nil {
		return err
	}
	// Older Windows wrappers forward version flags through this default entry.
	if isCodexRawVersionFlag(forwardArgs) {
		return runCodexRawVersion(ctx, forwardArgs, runtime)
	}
	// Codex's upstream `update` command only knows how to update installations
	// created by its own bootstrap installer. An AIH-managed CLI is installed
	// side-by-side under the managed runtime root, so forwarding this subcommand
	// makes the upstream CLI report that it cannot detect an installation method.
	// Keep the update on the same AIH lifecycle path as `aih codex update`, which
	// stages, verifies and activates a new runtime without touching the current
	// one until validation succeeds.
	if updateArgs, ok := codexUpdateCommandArgs(forwardArgs); ok {
		return runProviderUpdate(ctx, "codex", updateArgs, runtime)
	}

	envMap := environmentSliceMap(os.Environ())
	aiHome := strings.TrimSpace(envMap["AIH_HOME_DIR"])
	if aiHome == "" {
		if home := strings.TrimSpace(envMap["HOME"]); home != "" {
			aiHome = filepath.Join(home, ".ai_home")
		}
	}
	hostHome := strings.TrimSpace(envMap["HOME"])
	spawnEnv, err := codexappserverws.BuildSpawnEnv(ctx, codexappserverws.SpawnEnvOptions{
		AIHomeDir: aiHome, HostHomeDir: hostHome, BaseEnv: os.Environ(),
	})
	if err != nil {
		return err
	}
	spawnMap := environmentSliceMap(spawnEnv)
	codexHome := strings.TrimSpace(spawnMap["CODEX_HOME"])
	if codexHome == "" {
		codexHome = filepath.Join(hostHome, providerroot.ConfigDir("codex"))
	}
	configPath := filepath.Join(codexHome, "config.toml")
	if _, healErr := codexappconfig.HealConfigFile(configPath, codexappconfig.HealOptions{}); healErr != nil {
		return healErr
	}
	// environments.toml 是未文档化接口：同步失败绝不影响 CLI 启动。
	// 被跳过的连接原因只写 stderr，不污染 codex 的 stdout。
	syncCodexEnvironments(ctx, aiHome, codexHome, runtime.stderr)
	repairProjectedRollouts(ctx, codexHome)

	if !codexappconfig.HasCodexModelProviderArg(forwardArgs) {
		apiKey := strings.TrimSpace(spawnMap["OPENAI_API_KEY"])
		baseURL := strings.TrimSpace(spawnMap["OPENAI_BASE_URL"])
		if apiKey != "" && baseURL != "" {
			forwardArgs = codexappconfig.InjectProviderArgs(forwardArgs, codexappconfig.BuildProviderArgs(spawnMap, codexappconfig.ProviderArgsOptions{}))
		}
	}
	if !hasStartupPolicyArg(forwardArgs) {
		forwardArgs = append(codexappconfig.BuildStartupPolicyArgs(), forwardArgs...)
	}
	if aiHome != "" {
		accountRef := ""
		if accounts, openErr := codexappconfig.OpenAccountStore(aiHome); openErr == nil {
			accountRef = accounts.DefaultCodexAccountRef(ctx)
		}
		driveMode := resolveCodexDefaultDriveMode(spawnMap, configPath, forwardArgs)
		if agentArgs, agentErr := codexagents.ResolveCLIArgs(ctx, aiHome, accountRef, driveMode, forwardArgs); agentErr == nil && len(agentArgs) > 0 {
			forwardArgs = codexagents.InsertSubcommandArgs(forwardArgs, agentArgs)
		}
	}
	// 显式 --remote 表示调用方（例如 TUI 断线提示）要接回既有 app-server：
	// 不再启动新的本地 app-server，并按 URL 补上 per-launch token。
	explicitRemote := hasExplicitRemoteArg(forwardArgs)
	if explicitRemote {
		injected, tokenErr := withLocalRemoteToken(spawnEnv, forwardArgs)
		if tokenErr != nil {
			return tokenErr
		}
		spawnEnv = injected
	}
	codexstatepage.AlignDirectResumeProvider(ctx, hostHome, forwardArgs, spawnEnv)
	if codexexecintent.IsExecResume(forwardArgs) {
		prepared, lease, prepErr := codexexecintent.Prepare(ctx, "codex", upstream, forwardArgs, spawnEnv)
		if prepErr != nil {
			lease.Release()
			return prepErr
		}
		command := exec.CommandContext(ctx, upstream, prepared...)
		command.Env = spawnEnv
		command.Stdin = runtime.stdin
		command.Stdout = runtime.stdout
		command.Stderr = runtime.stderr
		if err := command.Start(); err != nil {
			lease.Release()
			return err
		}
		if lease != nil && lease.Lost != nil {
			go func() {
				select {
				case <-lease.Lost:
					_, _ = runtime.stderr.Write([]byte("[aih] codex_exec_intent_lease_lost\n"))
					if command.Process != nil {
						_ = command.Process.Kill()
					}
				case <-ctx.Done():
				}
			}()
		}
		runErr := command.Wait()
		lease.Release()
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			return cliExitCode{code: exitErr.ExitCode()}
		}
		return runErr
	}
	if interactive && !explicitRemote && !localAppServerDisabled(envMap, forwardArgs) {
		if codexappconfig.HasPermissionOverrides(forwardArgs) {
			// 远程任务上的 /resume 与 /fork 会被 Codex 整单拒绝（“Permission overrides
			// are not supported…”）。用户显式给了权限参数时优先保留其权限意图，
			// 改用本地 app-server；不再注入 --remote。
			_, _ = runtime.stderr.Write([]byte("[aih] 检测到权限覆盖参数；本次使用本地 app-server，远程恢复不支持权限覆盖。\n"))
		} else {
			proxy, proxyErr := startLocalAppServer(ctx, upstream, forwardArgs, spawnEnv, "", true, runtime.stderr)
			if proxyErr != nil {
				return proxyErr
			}
			launchArgs := append([]string{"--remote", proxy.RemoteURL, "--remote-auth-token-env", localRemoteTokenEnv}, forwardArgs...)
			command := exec.CommandContext(ctx, upstream, launchArgs...)
			command.Env = append(append([]string{}, spawnEnv...), localRemoteTokenEnv+"="+proxy.Token)
			command.Stdin = runtime.stdin
			command.Stdout = runtime.stdout
			command.Stderr = runtime.stderr
			runErr := command.Run()
			proxy.Close()
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				return cliExitCode{code: exitErr.ExitCode()}
			}
			return runErr
		}
	}
	commandArgs := append([]string{upstream}, forwardArgs...)
	if goruntime.GOOS != "windows" && os.Getenv("AIH_TMUX_WRAPPED") != "1" {
		return syscall.Exec(upstream, commandArgs, spawnEnv)
	}
	command := exec.CommandContext(ctx, upstream, forwardArgs...)
	command.Env = spawnEnv
	command.Stdin = runtime.stdin
	command.Stdout = runtime.stdout
	command.Stderr = runtime.stderr
	err = command.Run()
	if exitErr, ok := err.(*exec.ExitError); ok {
		return cliExitCode{code: exitErr.ExitCode()}
	}
	return err
}

// codexUpdateCommandArgs detects the upstream update subcommand while honoring
// Codex global options that consume a following value. Global options are
// intentionally omitted from the AIH lifecycle call because they configure a
// normal Codex invocation, not the package manager operation.
func codexUpdateCommandArgs(args []string) ([]string, bool) {
	expectValue := false
	for index, argument := range args {
		if expectValue {
			expectValue = false
			continue
		}
		if argument == "--" {
			return nil, false
		}
		if isCodexGlobalValueOption(argument) {
			expectValue = true
			continue
		}
		if strings.HasPrefix(argument, "-") {
			continue
		}
		if argument != "update" {
			return nil, false
		}
		return append([]string(nil), args[index+1:]...), true
	}
	return nil, false
}

func isCodexGlobalValueOption(argument string) bool {
	for _, option := range codexhooks.CodexGlobalValueOptions {
		if argument == option {
			return true
		}
	}
	return false
}

// repairProjectedRollouts 复刻 Node 启动前的最佳努力修复：把指向已删除投影目录的
// rollout_path 改回共享会话存储。失败不影响启动。
func repairProjectedRollouts(ctx context.Context, codexHome string) {
	root := strings.TrimSpace(codexHome)
	if root == "" {
		return
	}
	request, err := json.Marshal(map[string]any{
		"version": 1, "op": "projected-rollout-repair", "codexHome": root, "threadId": "", "limit": 500,
	})
	if err != nil {
		return
	}
	_, _ = codexstatepage.RepairProjectedRollouts(ctx, request)
}

func resolveCodexDefaultDriveMode(spawnMap map[string]string, configPath string, args []string) codexagents.DriveMode {
	if baseURL := strings.TrimSpace(spawnMap["OPENAI_BASE_URL"]); baseURL != "" {
		return codexagents.DriveModeForBaseURL(baseURL)
	}
	for index, arg := range args {
		if strings.Contains(arg, "model_provider=aih_server") || strings.Contains(arg, `model_provider="aih_server"`) {
			return codexagents.DriveModeAIHServer
		}
		if (arg == "-c" || arg == "--config") && index+1 < len(args) {
			next := strings.TrimSpace(args[index+1])
			if next == "model_provider=aih_server" || next == `model_provider="aih_server"` {
				return codexagents.DriveModeAIHServer
			}
		}
	}
	if raw, err := os.ReadFile(configPath); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") {
				break
			}
			if key, val, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(key) == "model_provider" {
				cleaned := strings.Trim(strings.TrimSpace(val), `"'`)
				if cleaned == codexappconfig.AIHProviderKey {
					return codexagents.DriveModeAIHServer
				}
			}
		}
	}
	return codexagents.DriveModeOAuth
}

func environmentSliceMap(entries []string) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if ok {
			values[name] = value
		}
	}
	return values
}

func hasStartupPolicyArg(args []string) bool {
	for index, arg := range args {
		if arg == "-c" && index+1 < len(args) && strings.Contains(args[index+1], "suppress_unstable_features_warning") {
			return true
		}
		if strings.HasPrefix(arg, "--config=") && strings.Contains(arg, "suppress_unstable_features_warning") {
			return true
		}
	}
	return false
}

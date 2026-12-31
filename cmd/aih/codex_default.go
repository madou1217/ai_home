package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/host/codexdefault"
	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
)

// codexDefaultResult separates state selection from optional host UI effects.
// The Node front-door adapter performs the existing Desktop reload/restart only
// after this Go transaction reports success; it never implements account writes.
type codexDefaultResult struct {
	OK            bool   `json:"ok"`
	Gateway       bool   `json:"gateway"`
	AccountRef    string `json:"accountRef,omitempty"`
	CLIAccountID  string `json:"cliAccountId,omitempty"`
	ConfigPath    string `json:"configPath"`
	RestartClient bool   `json:"restartClient"`
	ForceQuit     bool   `json:"forceQuit"`
}

func runCodexDefaultCommand(ctx context.Context, arguments []string, runtime commandRuntime) error {
	const usage = "用法: aih codex set-default [<id>|.aih-server] [--restart-client|--force-quit-client] / aih codex unset-default [--restart-client|--force-quit-client]"
	if len(arguments) == 0 {
		return fmt.Errorf("%w: %s", errInvalidCommand, usage)
	}
	verb := strings.ToLower(arguments[0])
	if verb != "set-default" && verb != "unset-default" {
		return errInvalidCommand
	}
	var selector string
	var jsonOutput, restart, force bool
	for _, arg := range arguments[1:] {
		switch arg {
		case "--help", "-h":
			fmt.Fprintln(runtime.stdout, usage)
			return nil
		case "--json":
			if jsonOutput {
				return errInvalidCommand
			}
			jsonOutput = true
		case "--restart-client":
			restart = true
		case "--force-quit-client":
			restart = true
			force = true
		default:
			if verb == "unset-default" || selector != "" || strings.HasPrefix(arg, "-") {
				return fmt.Errorf("%w: %s", errInvalidCommand, usage)
			}
			selector = arg
		}
	}
	aiHome, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	host := lookupOrDefault(runtime.lookupEnv, "AIH_HOST_HOME", "")
	if host == "" {
		host, err = runtime.userHomeDir()
		if err != nil {
			return err
		}
	}
	host, err = filepath.Abs(host)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := codexdefault.Apply(ctx, codexdefault.Options{AIHomeDir: aiHome, HostHomeDir: host, AuthCommand: executable, Selector: selector, LookupEnv: runtime.lookupEnv})
	if err != nil {
		return err
	}
	effects := applyCodexDefaultClientEffects(ctx, aiHome, host, executable, restart, force)
	if jsonOutput {
		return json.NewEncoder(runtime.stdout).Encode(codexDefaultResult{OK: true, Gateway: out.Gateway, AccountRef: out.AccountRef, CLIAccountID: out.CLIAccountID, ConfigPath: out.ConfigPath, RestartClient: restart, ForceQuit: force})
	}
	notes := append([]string{}, effects...)
	if !restart {
		notes = append(notes, "Codex 宿主配置已保存；已运行的 Desktop 客户端需要重启后加载。")
	}
	mode := "原生账号"
	if out.Gateway {
		mode = "AIH Server"
	}
	if renderOperationHUD(runtime, "Codex 默认账号", mode, []cliKV{{"账号别名", out.CLIAccountID}, {"AccountRef", out.AccountRef}, {"配置路径", out.ConfigPath}, {"重启客户端", fmt.Sprint(restart)}, {"强制退出", fmt.Sprint(force)}}, notes) {
		return nil
	}
	if out.Gateway {
		fmt.Fprintln(runtime.stdout, "[Success] Set AIH Server as the default provider for codex.")
	} else {
		fmt.Fprintf(runtime.stdout, "[Success] Set Account ID %s as default for codex in ai-home and synced host config.\n", out.CLIAccountID)
	}
	if !restart {
		fmt.Fprintln(runtime.stdout, "[aih] Codex host configuration saved; restart an already-running Desktop client to load it.")
	}
	for _, msg := range effects {
		fmt.Fprintf(runtime.stdout, "[aih] %s\n", msg)
	}
	return nil
}

func applyCodexDefaultClientEffects(ctx context.Context, aiHome, hostHome, goBinary string, restart, force bool) []string {
	var effects []string
	// 刷新桌面端 / VSCode 扩展已运行的 codex app-server，使默认账号切换无需重装扩展即可生效。
	desktopHooks := codexhooks.NewDesktopHookService(codexhooks.DesktopHookOptions{
		AIHomeDir:    aiHome,
		HostHomeDir:  hostHome,
		GoBinaryPath: goBinary,
	})
	_ = desktopHooks.RestartRunningAppServers()
	vscodeHooks := codexhooks.NewVscodeHookService(codexhooks.VscodeHookOptions{
		AIHomeDir:    aiHome,
		HostHomeDir:  hostHome,
		GoBinaryPath: goBinary,
	})
	_ = vscodeHooks.RestartRunningAppServers()
	if !restart {
		return effects
	}
	res := restartCodexDesktopClient(ctx, aiHome, hostHome, force)
	if res.Message != "" {
		effects = append(effects, res.Message)
	}
	return effects
}

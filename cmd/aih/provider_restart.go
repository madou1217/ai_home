package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// parseProviderClientRestartArgs 解析 `aih <provider> [<id>] --restart-client|--force-quit-client`。
// 只检查显式 `--` 之前的参数；遇到未知选项或多余位置参数返回 valid=false。
func parseProviderClientRestartArgs(arguments []string) (accountToken string, wantRestart, force, valid bool) {
	for _, raw := range arguments {
		arg := strings.TrimSpace(raw)
		if arg == "--" {
			break
		}
		switch arg {
		case "--restart-client":
			wantRestart = true
		case "--force-quit-client":
			wantRestart = true
			force = true
		case "--desktop":
			// 允许与 --desktop 组合书写。
		default:
			if strings.HasPrefix(arg, "-") {
				return "", wantRestart, force, false
			}
			if accountToken != "" || !isDesktopAccountToken(arg) {
				return "", wantRestart, force, false
			}
			accountToken = arg
		}
	}
	return accountToken, wantRestart, force, wantRestart
}

// runProviderClientRestart 实现任意支持桌面端的 Provider/Harness 的重启：
//   - aih <provider> --restart-client [--force-quit-client]       重启本地宿主桌面客户端
//   - aih <provider> <id> --restart-client [--force-quit-client]  重启指定账号桌面客户端
func runProviderClientRestart(
	ctx context.Context,
	providerID string,
	accountToken string,
	force bool,
	runtime commandRuntime,
) error {
	if !providerHasDesktopClient(providerID) {
		return fmt.Errorf("%w: %s 没有桌面客户端，不支持 --restart-client", errInvalidCommand, providerID)
	}
	aiHome, _ := resolveAIHomeDir(runtime)
	hostHome := lookupOrDefault(runtime.lookupEnv, "AIH_HOST_HOME", "")
	if hostHome == "" {
		hostHome, _ = runtime.userHomeDir()
	}
	if hostHome != "" {
		if abs, err := filepath.Abs(hostHome); err == nil {
			hostHome = abs
		}
	}
	if providerID == "codex" {
		if executable, err := os.Executable(); err == nil {
			_ = applyCodexDefaultClientEffects(ctx, aiHome, hostHome, executable, false, false)
		}
	}

	if strings.TrimSpace(accountToken) != "" {
		if providerID == "codex" {
			// Codex 默认使用宿主 ChatGPT.app / Codex.app；若存在该账号隔离实例则先走隔离重启，
			// 否则重启宿主桌面端。
			if restarted, err := tryRestartAccountDesktopViaAPI(ctx, providerID, accountToken, runtime, true); err == nil && restarted {
				return nil
			}
			res := restartHostDesktopClient(ctx, providerID, aiHome, hostHome, force)
			if res.Message != "" {
				_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s\n", res.Message)
			}
			return nil
		}
		return runProviderRestart(ctx, providerID, accountToken, runtime)
	}

	res := restartHostDesktopClient(ctx, providerID, aiHome, hostHome, force)
	if res.Message != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s\n", res.Message)
	}
	return nil
}

// runProviderRestart 实现带账号的桌面端重启（set-default --restart-client 与 aih <provider> <id> --restart-client）：
// 经 Management API 先 close 再 open 桌面应用。
func runProviderRestart(
	ctx context.Context,
	providerID string,
	accountToken string,
	runtime commandRuntime,
) error {
	if !isDesktopAccountToken(accountToken) {
		return fmt.Errorf("%w: Invalid ID. Usage: aih %s [<id>] --restart-client", errInvalidCommand, providerID)
	}
	_, err := tryRestartAccountDesktopViaAPI(ctx, providerID, accountToken, runtime, false)
	return err
}

func tryRestartAccountDesktopViaAPI(
	ctx context.Context,
	providerID string,
	accountToken string,
	runtime commandRuntime,
	onlyIfRunning bool,
) (bool, error) {
	view, err := resolveProviderAccountView(ctx, providerID, accountToken, runtime)
	if err != nil {
		return false, err
	}
	client, err := newAccountManagementClient(runtime)
	if err != nil {
		return false, err
	}
	// 先尽力关闭；未运行时 close 返回 not_running/skipped 属于正常情况。
	closeRes, closeErr := client.OpenApp(ctx, providerID, view.AccountRef.String(), "desktop", "close")
	if onlyIfRunning && (closeErr != nil || !closeRes.OK || closeRes.Status != "closed") {
		return false, nil
	}
	result, err := client.OpenApp(ctx, providerID, view.AccountRef.String(), "desktop", "open")
	if err != nil {
		if isInstallRequiredError(err) {
			_, _ = fmt.Fprintf(
				runtime.stdout,
				"[aih] 未找到 %s 桌面端；先手动打开一次后重试 --restart-client。\n",
				providerID,
			)
			return true, nil
		}
		return false, fmt.Errorf("重启 %s 桌面端失败: %w", providerID, err)
	}
	switch {
	case result.OK && (result.Status == "launched" || result.Status == "restarted" || result.Status == "focused"):
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] Restarted local %s desktop client.\n", providerID)
	case result.InstallRequired:
		_, _ = fmt.Fprintf(
			runtime.stdout,
			"[aih] 未找到 %s 桌面端；先手动打开一次后重试 --restart-client。\n",
			providerID,
		)
	default:
		reason := strings.TrimSpace(result.Reason)
		if reason == "" {
			reason = strings.TrimSpace(result.Error)
		}
		if reason == "" {
			reason = "unavailable"
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] Desktop client restart skipped (%s).\n", reason)
	}
	return true, nil
}

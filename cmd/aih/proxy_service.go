package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/autostart"
)

const defaultProxyLabel = autostart.ProxyServiceLabel

func runProxyServiceCommand(ctx context.Context, args []string, runtime commandRuntime) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		writeProxyServiceUsage(runtime)
		return nil
	}
	action := strings.TrimSpace(args[0])
	switch action {
	case "install", "uninstall", "status", "start", "stop", "restart", "enable", "disable":
	default:
		return errors.New("用法: aih proxy service <install|uninstall|status|start|stop|restart|enable|disable> [options]")
	}
	options, label, err := parseProxyServiceOptions(action, args[1:], runtime)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(executable); resolveErr == nil {
		executable = resolved
	}
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	hostHome, err := runtime.userHomeDir()
	if err != nil {
		return err
	}
	keyFile := options.managementKeyFile
	if keyFile == "" {
		keyFile = filepath.Join(home, "run", "proxy", "management.key")
	}
	if action == "install" {
		key := readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY")
		if _, statErr := os.Stat(keyFile); statErr == nil {
			key, err = readManagementKeyFile(keyFile)
			if err != nil {
				return err
			}
		}
		base := options.server
		if base == "" {
			base = resolveManagementBaseURL(runtime)
		}
		if options.ssh != "" {
			base = ""
		} // no local catalog fallback for remote names
		options.selector, err = managementproxy.StableSelector(ctx, options.selector, managementproxy.Config{BaseURL: base, ManagementKey: key, HTTPClient: runtime.managementAPI})
		if err != nil {
			return fmt.Errorf("请使用管理端稳定节点 ID 或地区范围，未安装服务: %w", err)
		}
		if _, statErr := os.Stat(keyFile); statErr != nil {
			if keyErr := writeManagementKeyFile(keyFile, readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY")); keyErr != nil {
				return fmt.Errorf("无法准备 Management Key 文件: %w", keyErr)
			}
		}
	}
	serviceArgs := buildProxyServiceArgs(options, keyFile)
	serviceOptions := autostart.Options{
		Label:               label,
		Home:                home,
		HostHome:            hostHome,
		ServerBinary:        executable,
		Args:                serviceArgs,
		Description:         "AI Home proxy service",
		WorkingDir:          filepath.Dir(executable),
		LogFile:             filepath.Join(home, "logs", "services", "proxy-serve.log"),
	}
	switch action {
	case "install":
		status, installErr := autostart.Install(ctx, serviceOptions)
		if installErr != nil {
			return installErr
		}
		writeProxyServiceStatus(runtime, status, serviceOptions.LogFile, options.json)
	case "uninstall":
		if err := autostart.Uninstall(ctx, serviceOptions); err != nil {
			return err
		}
		if options.json {
			writeProxyServiceJSON(runtime, map[string]any{"ok": true, "action": "uninstall"})
			return nil
		}
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] proxy service uninstalled")
	default:
		var info autostart.ServiceControlInfo
		var ctlErr error
		if action == "status" {
			info, ctlErr = autostart.InspectService(ctx, serviceOptions)
		} else {
			info, ctlErr = autostart.ControlService(ctx, serviceOptions, action)
		}
		if ctlErr != nil {
			return ctlErr
		}
		writeProxyServiceControlStatus(runtime, info, serviceOptions.LogFile, options.json)
	}
	return nil
}

func parseProxyServiceOptions(action string, args []string, runtime commandRuntime) (proxyServeOptions, string, error) {
	options, err := parseProxyServeOptions(args)
	if err != nil {
		return options, "", err
	}
	label := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_PROXY_SERVICE_LABEL"))
	if label == "" {
		label = defaultProxyLabel
	}
	return options, label, nil
}

// buildProxyServiceArgs 把代理入口关键参数完整写进后台服务命令行，避免 install 解析了端口却在落 plist 时丢失。
func buildProxyServiceArgs(options proxyServeOptions, keyFile string) []string {
	serviceArgs := []string{"proxy", "serve", "--selector", options.selector, "--management-key-file", keyFile, "--exit-with-parent"}
	if options.httpPort > 0 {
		serviceArgs = append(serviceArgs, "--http-port", fmt.Sprint(options.httpPort))
	}
	if !options.noSocks && options.socksPort > 0 {
		serviceArgs = append(serviceArgs, "--socks-port", fmt.Sprint(options.socksPort))
	}
	if options.server != "" {
		serviceArgs = append(serviceArgs, "--server", options.server)
	}
	if options.ssh != "" {
		serviceArgs = append(serviceArgs, "--ssh", options.ssh, "--ssh-remote-address", options.sshRemote, "--listen", options.listen)
		if options.sshVia != "" {
			serviceArgs = append(serviceArgs, "--ssh-via", options.sshVia)
		}
	}
	if options.noSocks {
		serviceArgs = append(serviceArgs, "--no-socks")
	}
	if options.system {
		serviceArgs = append(serviceArgs, "--system")
		if options.systemService != "" {
			serviceArgs = append(serviceArgs, "--system-service", options.systemService)
		}
		if options.systemForce {
			serviceArgs = append(serviceArgs, "--system-force")
		}
	}
	if options.tun {
		serviceArgs = append(serviceArgs, "--tun", "--tun-stack", options.tunStack, "--tun-dns", options.tunDNS, "--tun-mtu", fmt.Sprint(options.tunMTU))
		if options.tunInterface != "" {
			serviceArgs = append(serviceArgs, "--tun-interface", options.tunInterface)
		}
		if options.tunNoAutoRoute {
			serviceArgs = append(serviceArgs, "--tun-no-auto-route")
		}
		if options.tunStrictRoute {
			serviceArgs = append(serviceArgs, "--tun-strict-route")
		}
	}
	return serviceArgs
}

func writeProxyServiceStatus(runtime commandRuntime, status autostart.Status, logFile string, jsonOutput bool) {
	if jsonOutput {
		writeProxyServiceJSON(runtime, map[string]any{
			"ok": true, "label": status.Label, "installed": status.Installed,
			"loaded": status.Loaded, "pid": status.PID, "file": status.File, "log": logFile,
		})
		return
	}
	if renderProxyServiceStatusHUD(runtime, status, logFile) {
		return
	}
	_, _ = fmt.Fprintln(runtime.stdout, "[aih] proxy service")
	_, _ = fmt.Fprintf(runtime.stdout, "  label: %s\n", status.Label)
	_, _ = fmt.Fprintf(runtime.stdout, "  installed: %t\n", status.Installed)
	_, _ = fmt.Fprintf(runtime.stdout, "  loaded: %t\n", status.Loaded)
	_, _ = fmt.Fprintf(runtime.stdout, "  pid: %d\n", status.PID)
	_, _ = fmt.Fprintf(runtime.stdout, "  file: %s\n", status.File)
	_, _ = fmt.Fprintf(runtime.stdout, "  log: %s\n", logFile)
}

func writeProxyServiceControlStatus(runtime commandRuntime, info autostart.ServiceControlInfo, logFile string, jsonOutput bool) {
	if jsonOutput {
		writeProxyServiceJSON(runtime, map[string]any{
			"ok":               true,
			"label":            info.Label,
			"installed":        info.Installed,
			"loaded":           info.Loaded,
			"pid":              info.PID,
			"file":             info.File,
			"log":              logFile,
			"platform":         info.Platform,
			"backend":          info.Backend,
			"unitKind":         info.UnitKind,
			"running":          info.Running,
			"autoStartEnabled": info.AutoStartEnabled,
		})
		return
	}
	if renderProxyServiceControlHUD(runtime, info, logFile) {
		return
	}
	state := "已停止"
	if info.Running {
		state = "运行中"
	}
	autoLabel := "自启关闭"
	if info.AutoStartEnabled {
		autoLabel = "自启开启"
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] proxy service (%s / %s)\n  label: %s\n  state: %s (pid=%d, loaded=%t)\n  autostart: %s\n  file: %s\n  log: %s\n",
		info.Platform, info.Backend, info.Label, state, info.PID, info.Loaded, autoLabel, info.File, logFile)
}

func writeProxyServiceJSON(runtime commandRuntime, payload any) {
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
}

func writeProxyServiceUsage(runtime commandRuntime) {
	helpOut, helpDone := ofHelpOutput(runtime.stdout)
	defer helpDone()
	runtime.stdout = helpOut
	_, _ = fmt.Fprintln(runtime.stdout, "用法: aih proxy service <install|uninstall|status|start|stop|restart|enable|disable> [--selector ...] [--http-port <port>] [--socks-port <port>]")
	_, _ = fmt.Fprintln(runtime.stdout, "start/stop/restart 只管理进程生命周期，enable/disable 只开关登录自启，均保留服务与配置不删除。")
	_, _ = fmt.Fprintln(runtime.stdout, "install 使用 launchd（macOS）、systemd --user（Linux）或 Windows 登录任务托管 aih proxy serve。")
	_, _ = fmt.Fprintln(runtime.stdout, "Management Key 默认保存到 <aiHome>/run/proxy/management.key（0600）；可用 --management-key-file 覆盖。")
	_, _ = fmt.Fprintln(runtime.stdout, "可用 AIH_PROXY_SERVICE_LABEL 覆盖服务名。")
}

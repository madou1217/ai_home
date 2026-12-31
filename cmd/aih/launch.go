package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	goruntime "runtime"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/adapters/launcherstore"
	"github.com/madou1217/ai_home/internal/runtime/aihhome"
	"github.com/madou1217/ai_home/internal/runtime/appcatalog"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/launcherd"
	"github.com/madou1217/ai_home/internal/transport/http/webuilauncherapi"
)

func runLaunch(ctx context.Context, arguments []string, runtime commandRuntime) error {
	if len(arguments) == 0 || isLaunchHelp(arguments[0]) {
		writeLaunchUsage(runtime.stdout)
		return nil
	}
	subcommand := strings.ToLower(strings.TrimSpace(arguments[0]))
	rest := arguments[1:]
	if hasHelpToken(rest) {
		writeLaunchUsage(runtime.stdout)
		return nil
	}
	switch subcommand {
	case "show":
		return runLaunchShow(ctx, rest, runtime)
	case "toggle":
		return runLaunchToggle(ctx, rest, runtime)
	case "enable":
		return runLaunchEnable(rest, runtime)
	case "disable":
		return runLaunchDisable(rest, runtime)
	}

	homeDir, err := resolveLauncherAIHomeDir(runtime)
	if err != nil {
		return err
	}
	store, err := launcherstore.New(homeDir)
	if err != nil {
		return err
	}
	service, err := launcher.NewService(appcatalog.NewWithOptions(appcatalog.Options{CachePath: appcatalog.CachePath(homeDir)}), applaunch.New(), store, time.Now)
	if err != nil {
		return err
	}

	switch subcommand {
	case "apps":
		return runLaunchApps(ctx, service, rest, runtime)
	case "open":
		return runLaunchOpen(ctx, service, rest, runtime)
	case "catalog":
		return runLaunchCatalog(ctx, service, rest, runtime)
	case "status":
		return runLaunchStatus(ctx, service, rest, runtime)
	case "ui":
		return runLaunchUI(ctx, homeDir, service, rest, runtime)
	default:
		_, _ = fmt.Fprintf(runtime.stderr, "[aih launch] unknown subcommand: %s\n", subcommand)
		writeLaunchUsage(runtime.stderr)
		return cliExitCode{code: 1}
	}
}

func resolveLauncherAIHomeDir(runtime commandRuntime) (string, error) {
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return "", err
	}
	if explicit, found := runtime.lookupEnv("AIH_HOME_DIR"); !found || strings.TrimSpace(explicit) == "" {
		if hostAIHome := aihhome.ProjectedHostAIHome(home); hostAIHome != "" {
			return hostAIHome, nil
		}
	}
	return home, nil
}

func runLaunchApps(ctx context.Context, service *launcher.Service, args []string, runtime commandRuntime) error {
	jsonOutput := false
	opts := launcher.ListOptions{}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonOutput = true
		case arg == "--refresh":
			opts.Refresh = true
		case (arg == "--q" || arg == "--query") && i+1 < len(args):
			i++
			opts.Query = args[i]
		case strings.HasPrefix(arg, "--q="):
			opts.Query = strings.TrimPrefix(arg, "--q=")
		case strings.HasPrefix(arg, "--query="):
			opts.Query = strings.TrimPrefix(arg, "--query=")
		case arg == "--limit" && i+1 < len(args):
			i++
			parsed, err := strconv.Atoi(strings.TrimSpace(args[i]))
			if err != nil || parsed <= 0 {
				return fmt.Errorf("invalid --limit: %s", args[i])
			}
			opts.Limit = parsed
		case strings.HasPrefix(arg, "--limit="):
			parsed, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(arg, "--limit=")))
			if err != nil || parsed <= 0 {
				return fmt.Errorf("invalid --limit: %s", arg)
			}
			opts.Limit = parsed
		default:
			return fmt.Errorf("unknown flag for `aih launch apps`: %s", arg)
		}
	}

	result, err := service.List(ctx, opts)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, result)
	}
	if renderLaunchAppsHUD(runtime, result) {
		return nil
	}
	if len(result.Apps) == 0 {
		_, _ = fmt.Fprintln(runtime.stdout, "(no applications found)")
		return nil
	}
	for i, app := range result.Apps {
		shortID := app.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		label := "#" + strconv.Itoa(i+1)
		_, _ = fmt.Fprintf(
			runtime.stdout,
			"%-5s %-8s %-8s %-28s %s\n",
			label,
			shortID,
			app.Kind,
			truncateRunes(app.Name, 28),
			truncateRunes(app.Subtitle, 60),
		)
	}
	if result.Truncated {
		_, _ = fmt.Fprintf(runtime.stdout, "(truncated at %d applications)\n", len(result.Apps))
	}
	return nil
}

func runLaunchOpen(ctx context.Context, service *launcher.Service, args []string, runtime commandRuntime) error {
	jsonOutput := false
	selector := ""
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("unknown flag for `aih launch open`: %s", arg)
			}
			if selector != "" {
				return errors.New("`aih launch open` accepts only one <id|#index>")
			}
			selector = arg
		}
	}
	if selector == "" {
		return errors.New("usage: aih launch open <id|#index> [--json]")
	}
	app, err := service.ResolveSelector(ctx, selector)
	if err != nil {
		return err
	}
	opened, err := service.Open(ctx, app.ID)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, map[string]any{
			"ok":  true,
			"app": opened,
		})
	}
	_, _ = fmt.Fprintf(runtime.stdout, "opened %s (%s)\n", opened.Name, opened.ID)
	return nil
}

func runLaunchCatalog(ctx context.Context, service *launcher.Service, args []string, runtime commandRuntime) error {
	wireOutput := false
	opts := launcher.ListOptions{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--wire":
			wireOutput = true
		case arg == "--refresh":
			opts.Refresh = true
		case (arg == "--q" || arg == "--query") && i+1 < len(args):
			i++
			opts.Query = args[i]
		case strings.HasPrefix(arg, "--q="):
			opts.Query = strings.TrimPrefix(arg, "--q=")
		case strings.HasPrefix(arg, "--query="):
			opts.Query = strings.TrimPrefix(arg, "--query=")
		case arg == "--limit" && i+1 < len(args):
			i++
			parsed, err := strconv.Atoi(strings.TrimSpace(args[i]))
			if err != nil || parsed <= 0 {
				return fmt.Errorf("invalid --limit: %s", args[i])
			}
			opts.Limit = parsed
		case strings.HasPrefix(arg, "--limit="):
			parsed, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(arg, "--limit=")))
			if err != nil || parsed <= 0 {
				return fmt.Errorf("invalid --limit: %s", arg)
			}
			opts.Limit = parsed
		default:
			return fmt.Errorf("unknown flag for `aih launch catalog`: %s", arg)
		}
	}

	result, err := service.List(ctx, opts)
	if err != nil {
		return err
	}
	if !wireOutput {
		return writeLaunchJSON(runtime.stdout, result)
	}
	// Wire format (§8.4/§9): LAUNCH1\t<b64 id>\t<b64 name>\t<b64 subtitle>\t<b64 icon>\t<b64 kind>\t<0|1 terminal>\t<b64 path>[\t<b64 aliases>[\t<boost>]]
	for _, app := range result.Apps {
		if _, err := fmt.Fprintln(runtime.stdout, launcherd.FormatWireApp(app)); err != nil {
			return err
		}
	}
	return nil
}

func runLaunchShow(ctx context.Context, args []string, runtime commandRuntime) error {
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		default:
			return fmt.Errorf("unknown flag for `aih launch show`: %s", arg)
		}
	}
	configured := withLocalGatewayDefaults(ctx, runtime)
	baseURL := strings.TrimRight(strings.TrimSpace(lookupOrDefault(configured.lookupEnv, "AIH_SERVER_BASE_URL", defaultGatewayBaseURL)), "/")
	if baseURL == "" {
		baseURL = defaultGatewayBaseURL
	}
	managementKey := strings.TrimSpace(lookupOrDefault(configured.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY", ""))
	if managementKey == "" {
		if homeDir, err := resolveLauncherAIHomeDir(runtime); err == nil && homeDir != "" {
			managementKey = resolveManagementKey(homeDir)
		}
	}
	if managementKey == "" {
		return errors.New("management key not configured (set AIH_SERVER_MANAGEMENT_KEY or configure local server)")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+webuilauncherapi.Path+"/show", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	req.Header.Set("Accept", "application/json")
	resp, err := configured.managementAPI.Do(req)
	if err != nil {
		return fmt.Errorf("request %s failed: %w", req.URL.String(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		var errPayload struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &errPayload) == nil && (errPayload.Message != "" || errPayload.Error != "") {
			msg := errPayload.Message
			if msg == "" {
				msg = errPayload.Error
			}
			return fmt.Errorf("HTTP %d (%s): %s", resp.StatusCode, errPayload.Error, msg)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, map[string]any{"ok": true})
	}
	_, _ = fmt.Fprintln(runtime.stdout, "launcher shown")
	return nil
}

func runLaunchUI(ctx context.Context, homeDir string, service *launcher.Service, args []string, runtime commandRuntime) error {
	daemonMode := false
	socketPath := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--daemon":
			daemonMode = true
		case arg == "--socket" && i+1 < len(args):
			i++
			socketPath = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--socket="):
			socketPath = strings.TrimSpace(strings.TrimPrefix(arg, "--socket="))
		default:
			return fmt.Errorf("unknown flag for `aih launch ui`: %s", arg)
		}
	}
	if goruntime.GOOS != "linux" {
		return fmt.Errorf("`aih launch ui` 仅支持 Linux 桌面（当前平台：%s）", goruntime.GOOS)
	}
	if !launcherd.HasDesktopSession() {
		return errors.New("未检测到 Linux 桌面会话（DISPLAY 和 WAYLAND_DISPLAY 均为空）")
	}
	if socketPath == "" {
		socketPath = launcherd.DefaultSocketPathForHome(homeDir)
	}

	if daemonMode {
		exePath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("无法定位当前 aih 可执行文件: %w", err)
		}
		pid, logPath, err := launcherd.StartDetached(ctx, exePath, homeDir, socketPath)
		if err != nil {
			if errors.Is(err, launcherd.ErrAlreadyRunning) {
				_, _ = fmt.Fprintf(runtime.stdout, "launcher ui 已在运行 (socket=%s)\n", socketPath)
				return nil
			}
			return err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "launcher ui started in background (pid=%d, socket=%s, log=%s)\n", pid, socketPath, logPath)
		return nil
	}

	daemon, err := launcherd.New(launcherd.Options{
		AIHomeDir:  homeDir,
		SocketPath: socketPath,
		Service:    service,
		LogOutput:  runtime.stderr,
	})
	if err != nil {
		return err
	}
	sigCtx, cancel := launcherd.WithShutdownSignals(ctx)
	defer cancel()
	defer func() { _ = daemon.Close() }()
	if err := daemon.Run(sigCtx); err != nil {
		if errors.Is(err, launcherd.ErrAlreadyRunning) {
			_, _ = fmt.Fprintf(runtime.stdout, "launcher ui 已在运行 (socket=%s)\n", socketPath)
			return nil
		}
		return err
	}
	return nil
}

func runLaunchToggle(ctx context.Context, args []string, runtime commandRuntime) error {
	socketPath := ""
	jsonOutput := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonOutput = true
		case arg == "--socket" && i+1 < len(args):
			i++
			socketPath = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--socket="):
			socketPath = strings.TrimSpace(strings.TrimPrefix(arg, "--socket="))
		default:
			return fmt.Errorf("unknown flag for `aih launch toggle`: %s", arg)
		}
	}
	if goruntime.GOOS != "linux" {
		return fmt.Errorf("`aih launch toggle` 仅支持 Linux（macOS/Windows 请使用 `aih launch show`）")
	}
	if socketPath == "" {
		homeDir, _ := resolveLauncherAIHomeDir(runtime)
		socketPath = launcherd.DefaultSocketPathForHome(homeDir)
	}
	if err := launcherd.SendCommand(ctx, socketPath, "toggle"); err != nil {
		return fmt.Errorf("%w（请先运行 `aih launch ui` 或 `aih launch ui --daemon`）", err)
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, map[string]any{"ok": true, "socket": socketPath})
	}
	_, _ = fmt.Fprintln(runtime.stdout, "launcher toggled")
	return nil
}

func runLaunchEnable(args []string, runtime commandRuntime) error {
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		default:
			return fmt.Errorf("unknown flag for `aih launch enable`: %s", arg)
		}
	}
	if goruntime.GOOS != "linux" {
		return fmt.Errorf("`aih launch enable` 仅支持 Linux XDG autostart（当前平台：%s）", goruntime.GOOS)
	}
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位当前 aih 可执行文件: %w", err)
	}
	desktopPath, err := launcherd.EnableAutostart(exePath)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, map[string]any{
			"ok":        true,
			"autostart": true,
			"path":      desktopPath,
		})
	}
	_, _ = fmt.Fprintf(runtime.stdout, "enabled autostart: %s\n", desktopPath)
	return nil
}

func runLaunchDisable(args []string, runtime commandRuntime) error {
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		default:
			return fmt.Errorf("unknown flag for `aih launch disable`: %s", arg)
		}
	}
	if goruntime.GOOS != "linux" {
		return fmt.Errorf("`aih launch disable` 仅支持 Linux XDG autostart（当前平台：%s）", goruntime.GOOS)
	}
	desktopPath, removed, err := launcherd.DisableAutostart()
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, map[string]any{
			"ok":        true,
			"autostart": false,
			"removed":   removed,
			"path":      desktopPath,
		})
	}
	if removed {
		_, _ = fmt.Fprintf(runtime.stdout, "disabled autostart (removed %s)\n", desktopPath)
	} else {
		_, _ = fmt.Fprintf(runtime.stdout, "autostart already disabled (%s not found)\n", desktopPath)
	}
	return nil
}

func runLaunchStatus(ctx context.Context, service *launcher.Service, args []string, runtime commandRuntime) error {
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		default:
			return fmt.Errorf("unknown flag for `aih launch status`: %s", arg)
		}
	}
	status := service.Status(ctx)
	if goruntime.GOOS == "linux" {
		homeDir, _ := resolveLauncherAIHomeDir(runtime)
		sockPath := launcherd.DefaultSocketPathForHome(homeDir)
		desktop := launcherd.Status{
			Supported: launcherd.HasDesktopSession(),
			Autostart: launcherd.AutostartEnabled(),
		}
		socketReady := launcherd.ProbeSocket(ctx, sockPath)
		if jsonOutput {
			return writeLaunchJSON(runtime.stdout, struct {
				launcher.Status
				Desktop launcherd.Status `json:"desktop"`
				Socket  string           `json:"socket"`
				Running bool             `json:"running"`
			}{
				Status:  status,
				Desktop: desktop,
				Socket:  sockPath,
				Running: socketReady,
			})
		}
		linuxExtra := []cliKV{
			{Key: "桌面会话", Value: fmt.Sprintf("%t", desktop.Supported)},
			{Key: "运行中", Value: fmt.Sprintf("%t", socketReady)},
			{Key: "Socket", Value: ofTildePath(sockPath)},
			{Key: "自启", Value: fmt.Sprintf("%t", desktop.Autostart)},
		}
		if renderLaunchStatusHUD(runtime, status, linuxExtra) {
			return nil
		}
		_, _ = fmt.Fprintf(runtime.stdout, "Platform:    %s\n", status.Platform)
		_, _ = fmt.Fprintf(runtime.stdout, "Supported:   %t\n", status.Supported)
		_, _ = fmt.Fprintf(runtime.stdout, "Apps:        %d\n", status.Count)
		if status.GeneratedAt > 0 {
			_, _ = fmt.Fprintf(runtime.stdout, "GeneratedAt: %s\n", time.UnixMilli(status.GeneratedAt).UTC().Format(time.RFC3339))
		} else {
			_, _ = fmt.Fprintln(runtime.stdout, "GeneratedAt: -")
		}
		_, _ = fmt.Fprintf(runtime.stdout, "Desktop:     %t\n", desktop.Supported)
		_, _ = fmt.Fprintf(runtime.stdout, "Running:     %t\n", socketReady)
		_, _ = fmt.Fprintf(runtime.stdout, "Socket:      %s\n", sockPath)
		_, _ = fmt.Fprintf(runtime.stdout, "Autostart:   %t\n", desktop.Autostart)
		if status.LastError != "" {
			_, _ = fmt.Fprintf(runtime.stdout, "LastError:   %s\n", status.LastError)
		}
		return nil
	}
	if jsonOutput {
		return writeLaunchJSON(runtime.stdout, status)
	}
	if renderLaunchStatusHUD(runtime, status, nil) {
		return nil
	}
	_, _ = fmt.Fprintf(runtime.stdout, "Platform:    %s\n", status.Platform)
	_, _ = fmt.Fprintf(runtime.stdout, "Supported:   %t\n", status.Supported)
	_, _ = fmt.Fprintf(runtime.stdout, "Apps:        %d\n", status.Count)
	if status.GeneratedAt > 0 {
		_, _ = fmt.Fprintf(runtime.stdout, "GeneratedAt: %s\n", time.UnixMilli(status.GeneratedAt).UTC().Format(time.RFC3339))
	} else {
		_, _ = fmt.Fprintln(runtime.stdout, "GeneratedAt: -")
	}
	if status.LastError != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "LastError:   %s\n", status.LastError)
	}
	return nil
}

func isLaunchHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "help"
}

func writeLaunchUsage(w io.Writer) {
	w, helpDone := ofHelpOutput(w)
	defer helpDone()
	_, _ = fmt.Fprintln(w, "用法:")
	_, _ = fmt.Fprintln(w, "  aih launch apps [--json] [--q <关键词>] [--refresh] [--limit <N>]")
	_, _ = fmt.Fprintln(w, "  aih launch open <id|#序号> [--json]")
	_, _ = fmt.Fprintln(w, "  aih launch catalog [--wire] [--q <关键词>] [--refresh] [--limit <N>]")
	_, _ = fmt.Fprintln(w, "  aih launch show [--json]")
	_, _ = fmt.Fprintln(w, "  aih launch status [--json]")
	_, _ = fmt.Fprintln(w, "  aih launch ui [--daemon] [--socket <path>]")
	_, _ = fmt.Fprintln(w, "  aih launch toggle [--socket <path>] [--json]")
	_, _ = fmt.Fprintln(w, "  aih launch enable [--json]")
	_, _ = fmt.Fprintln(w, "  aih launch disable [--json]")
}

func writeLaunchJSON(w io.Writer, payload any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(payload)
}

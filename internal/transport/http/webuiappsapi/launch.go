package webuiappsapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/appguard"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyhealth"
	"github.com/madou1217/ai_home/internal/runtime/appproxyserve"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/launchflow"
	"github.com/madou1217/ai_home/internal/runtime/launchprofile"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

type launchRequest struct {
	ID            string   `json:"id"`
	Query         string   `json:"query"`
	Proxy         bool     `json:"proxy"`
	ProxyURL      string   `json:"proxyUrl"`
	ProxySelector string   `json:"proxySelector"`
	NetworkMode   string   `json:"networkMode"`
	DNS           string   `json:"dns"`
	Remember      *bool    `json:"remember"`
	Force         bool     `json:"force"`
	Arguments     []string `json:"arguments"`
}

func (handler *Handler) launch(ctx context.Context, payload launchRequest) commandResult {
	result, err := handler.catalog.List(ctx, launcher.ListOptions{})
	if err != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "list_apps_failed", "message": err.Error()}}
	}
	app, err := resolveApp(result.Apps, strings.TrimSpace(payload.ID), strings.TrimSpace(payload.Query))
	if err != nil {
		code := "app_not_found"
		if errors.Is(err, launcher.ErrQueryAmbiguous) {
			code = "app_ambiguous"
		}
		return commandResult{http.StatusBadRequest, map[string]any{"ok": false, "error": code}}
	}
	if app.Kind == "uwp" {
		existing, listErr := appsessions.New(handler.aiHomeDir).List(ctx)
		if listErr == nil {
			for _, instance := range existing {
				if instance.AppID == app.ID && instance.ActiveNow() {
					return commandResult{http.StatusConflict, map[string]any{
						"ok":         false,
						"error":      "app_single_instance",
						"message":    "该应用是单实例 UWP，已在运行；请先结束现有实例",
						"instanceId": instance.ID,
					}}
				}
			}
		}
	}
	selector := strings.TrimSpace(payload.ProxySelector)
	customURL := strings.TrimSpace(payload.ProxyURL)
	if selector != "" && customURL != "" {
		return commandResult{http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "proxySelector 与 proxyUrl 只能指定一个"}}
	}
	networkMode := strings.TrimSpace(payload.NetworkMode)
	switch netguard.Mode(networkMode) {
	case "", netguard.ModeDirect, netguard.ModeCooperative, netguard.ModeStrict:
	default:
		return commandResult{http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "networkMode 必须是 direct / cooperative / strict_proxy"}}
	}
	dnsMode := netguard.DNSMode(strings.TrimSpace(payload.DNS))
	switch dnsMode {
	case netguard.DNSProxy, netguard.DNSBridge, netguard.DNSLocal:
	case "":
		dnsMode = netguard.DNSProxy
	default:
		return commandResult{http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "dns 必须是 proxy / doh_bridge / local"}}
	}
	entry := appproxyserve.Entry{}
	proxyURL := ""
	if payload.Proxy || selector != "" {
		if selector != "" {
			if handler.proxyEntries == nil {
				return commandResult{http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "proxy_entries_unavailable", "message": "临时节点/地区入口不可用"}}
			}
			ensured, entryErr := handler.proxyEntries.Ensure(ctx, selector)
			if entryErr != nil {
				return commandResult{http.StatusBadGateway, map[string]any{"ok": false, "error": "proxy_entry_failed", "message": entryErr.Error()}}
			}
			entry = ensured
			proxyURL = entry.URL
		} else {
			proxyURL = customURL
			if proxyURL == "" {
				proxyURL = applaunch.DefaultProxyURL(handler.aiHomeDir)
			}
		}
	}
	preflightWarning := ""
	strictMode := netguard.Mode(networkMode) == netguard.ModeStrict
	sandboxGUI := false
	if strictMode {
		if proxyURL == "" {
			return commandResult{http.StatusConflict, map[string]any{
				"ok":      false,
				"error":   "preflight_failed",
				"message": "严格隔离需要先选择代理；直连模式不能开启严格隔离",
			}}
		}
		if runtime.GOOS == "darwin" {
			if applaunch.ProxyModeFor(app) != applaunch.ProxyModeChromium {
				return commandResult{http.StatusConflict, map[string]any{
					"ok":          false,
					"error":       "guard_unavailable",
					"message":     "macOS 严格隔离目前只支持 Chromium/Electron 应用（sandbox-exec）",
					"canContinue": false,
				}}
			}
			sandboxGUI = true
		} else if err := appguard.Available(appguard.Spec{AIHomeDir: handler.aiHomeDir}); err != nil {
			return commandResult{http.StatusConflict, map[string]any{
				"ok":          false,
				"error":       "guard_unavailable",
				"message":     "NetGuard 不可用：" + err.Error(),
				"canContinue": false,
			}}
		}
	}
	if proxyURL != "" {
		health, detail := appproxyhealth.CheckTunnel(ctx, proxyURL)
		if health != "ok" {
			if !payload.Force {
				return commandResult{http.StatusConflict, map[string]any{
					"ok":      false,
					"error":   "preflight_failed",
					"message": "代理入口不可用：" + detail,
					"preflight": map[string]any{
						"proxyUrl": proxyURL,
						"health":   health,
						"detail":   detail,
					},
				}}
			}
			preflightWarning = "代理入口不可用（已按请求继续）：" + detail
		}
	}
	if len(payload.Arguments) > 16 {
		return commandResult{http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "arguments 过多"}}
	}
	extraArgs := make([]string, 0, len(payload.Arguments))
	for _, argument := range payload.Arguments {
		argument = strings.TrimSpace(argument)
		if argument == "" || len(argument) > 1024 || strings.ContainsAny(argument, "\r\n\x00") {
			return commandResult{http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "arguments 含非法值"}}
		}
		extraArgs = append(extraArgs, argument)
	}
	launchOptions := applaunch.ProxyOptions{
		URL:         proxyURL,
		AIHomeDir:   handler.aiHomeDir,
		ProfileDir:  applaunch.ProfileDir(app, proxyURL, handler.aiHomeDir),
		ExtraArgs:   extraArgs,
		Independent: true,
		Sandbox:     sandboxGUI,
	}
	// Strict Windows launches of direct executables are held suspended until
	// the guard is attached, so the app cannot make its first connection
	// before its instance proxy is enforced. Shell/UWP activations cannot be
	// suspended and still fall back to the post-launch attach.
	earlyGuardPID := 0
	earlyGuardBackend := ""
	earlyPID := 0
	earlyDNSMode := ""
	earlyDNSAddr := ""
	earlyGuardInstanceID := ""
	if strictMode && !sandboxGUI && runtime.GOOS == "windows" {
		launchOptions.HoldFor = func(pid int) error {
			logPath := ""
			statusPath := ""
			if strings.TrimSpace(handler.aiHomeDir) != "" {
				logPath = filepath.Join(handler.aiHomeDir, "logs", "app-guard", fmt.Sprintf("early-%d.log", pid))
				statusPath = filepath.Join(handler.aiHomeDir, "logs", "app-guard", fmt.Sprintf("early-%d.json", pid))
			}
			result, err := appguard.StartWithStatus(appguard.Spec{
				AIHomeDir:  handler.aiHomeDir,
				RootPID:    pid,
				ProxyURL:   proxyURL,
				DNS:        dnsMode,
				LogPath:    logPath,
				StatusPath: statusPath,
			})
			if err != nil {
				return fmt.Errorf("严格模式预挂 Guard 失败: %w", err)
			}
			earlyPID = pid
			earlyGuardPID = result.PID
			earlyGuardBackend = result.Backend
			earlyGuardInstanceID = result.InstanceID
			earlyDNSMode = string(result.Status.DNSMode)
			earlyDNSAddr = result.Status.DNSAddr
			return nil
		}
	}
	egressIP := ""
	if proxyURL != "" {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		egressIP, _ = appproxyhealth.EgressIP(probeCtx, proxyURL)
		cancel()
	}
	if err := ctx.Err(); err != nil {
		return commandResult{http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "launch_cancelled"}}
	}
	mode, err := handler.launcher.OpenWithProxy(ctx, app, launchOptions)
	if err != nil {
		if earlyGuardPID != 0 {
			appguard.StopInstance(handler.aiHomeDir, earlyGuardInstanceID, earlyGuardPID)
		}
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "launch_failed", "message": err.Error()}}
	}
	// The OS accepted the launch. A disconnect, timeout or shutdown must
	// not interrupt ownership recording or detach an already active guard.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	instance, recordErr := launchflow.Record(finish, launchflow.Options{
		Strict:     strictMode,
		Home:       handler.aiHomeDir,
		App:        app,
		ProxyURL:   proxyURL,
		ProfileDir: applaunch.ProfileDir(app, proxyURL, handler.aiHomeDir),
		EgressIP:   egressIP,
		Entry: launchflow.Entry{
			Selector: entry.Selector,
			Country:  entry.Country,
			CityCode: entry.CityCode,
			Region:   entry.Region,
			PID:      entry.PID,
		},
	}, mode)
	if recordErr != nil {
		if strictMode {
			logGuardRecordFailure(earlyGuardInstanceID, earlyPID, earlyGuardPID)
		}
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "record_failed", "message": recordErr.Error()}}
	}
	instance.DNSMode = string(dnsMode)
	guardWarning := ""
	if strictMode {
		// The ledger stays unverified until SetGuard commits the outcome.
		instance.GuardError = ""
		switch {
		case sandboxGUI:
			instance, guardWarning = handler.recordSandboxGuard(instance)
		case earlyGuardPID != 0:
			if earlyPID > 0 {
				found := false
				for _, pid := range instance.PIDs {
					if pid == earlyPID {
						found = true
						break
					}
				}
				if !found {
					instance.PIDs = append([]int{earlyPID}, instance.PIDs...)
				}
			}
			instance.GuardPID = earlyGuardPID
			instance.GuardBackend = earlyGuardBackend
			instance.GuardActive = true
			instance.DNSMode = earlyDNSMode
			instance.DNSAddr = earlyDNSAddr
			if err := appsessions.New(handler.aiHomeDir).SetGuard(instance.ID, earlyGuardPID, earlyGuardBackend, ""); err != nil {
				logGuardRecordFailure(earlyGuardInstanceID, earlyPID, earlyGuardPID)
				instance.GuardError = err.Error()
				guardWarning = "记录预挂 Guard 失败: " + err.Error()
			}
		default:
			instance, guardWarning = handler.startGuard(instance)
		}
	}
	if strictMode && (!instance.GuardActive || guardWarning != "") {
		// Opening the app already happened. Don't report a verified strict launch,
		// remember this as a success or automatically retry a side effect.
		return commandResult{http.StatusConflict, map[string]any{"ok": false, "error": "guard_unverified", "instanceId": instance.ID, "message": "应用已发起启动，但严格隔离未确认，请检查看台：" + guardWarning}}
	}
	dnsName := string(dnsMode)
	profile, profileErr := handler.rememberProfile(app, entry, proxyURL, selector, customURL, payload.Proxy, networkMode, dnsName, payload.Remember)
	responsePayload := map[string]any{
		"ok":            true,
		"app":           viewFor(app),
		"proxyUrl":      proxyURL,
		"proxyMode":     mode,
		"proxyLabel":    mode.Label(),
		"proxySelector": entry.Selector,
		"proxyRegion":   entry.Region,
		"proxyPid":      entry.PID,
		"instance":      instance,
		"preflight": map[string]any{
			"ok":      preflightWarning == "" && guardWarning == "",
			"warning": strings.TrimSpace(preflightWarning + " " + guardWarning),
		},
		"guard": map[string]any{
			"pid":     instance.GuardPID,
			"backend": instance.GuardBackend,
			"active":  instance.GuardActive,
			"error":   instance.GuardError,
		},
	}
	if profileErr != nil {
		responsePayload["profileError"] = profileErr.Error()
	} else if profile != nil {
		responsePayload["profile"] = profile
	}
	return commandResult{http.StatusOK, responsePayload}
}

// The guard can be shared. Retain its binding and record just the recovery
// identifiers, never the launch arguments, proxy URL or raw subprocess error.
func logGuardRecordFailure(id string, rootPID, guardPID int) {
	slog.Error("strict launch registration failed; verify app and guard before retrying", "instance", id, "root_pid", rootPID, "guard_pid", guardPID)
}

func (handler *Handler) recordSandboxGuard(instance appsessions.Instance) (appsessions.Instance, string) {
	pid := 0
	if len(instance.PIDs) > 0 {
		pid = instance.PIDs[0]
	}
	instance.GuardPID = pid
	instance.GuardBackend = "sandbox-exec"
	instance.GuardActive = pid > 0
	if pid == 0 {
		instance.GuardError = "未匹配到 sandbox 进程 PID"
	}
	if err := appsessions.New(handler.aiHomeDir).SetGuard(instance.ID, pid, "sandbox-exec", instance.GuardError); err != nil {
		logGuardRecordFailure(instance.ID, pid, pid)
		instance.GuardError = "记录 sandbox Guard 失败: " + err.Error()
		return instance, instance.GuardError
	}
	return instance, instance.GuardError
}

func (handler *Handler) startGuard(instance appsessions.Instance) (appsessions.Instance, string) {
	if len(instance.PIDs) == 0 {
		instance.GuardError = "未匹配到实例根进程，NetGuard 未启动"
		_ = appsessions.New(handler.aiHomeDir).SetGuard(instance.ID, 0, "", instance.GuardError)
		return instance, instance.GuardError
	}
	logPath := ""
	if strings.TrimSpace(handler.aiHomeDir) != "" {
		logPath = filepath.Join(handler.aiHomeDir, "logs", "app-guard", instance.ID+".log")
	}
	statusPath := ""
	if strings.TrimSpace(handler.aiHomeDir) != "" {
		statusPath = filepath.Join(handler.aiHomeDir, "logs", "app-guard", instance.ID+".json")
	}
	extraPIDs := []int(nil)
	siblingImage := ""
	if runtime.GOOS == "windows" && instance.Kind == "uwp" && strings.TrimSpace(instance.Executable) != "" {
		extraPIDs = appsessions.PIDsForExecutable(instance.Executable, instance.PIDs)
		siblingImage = instance.Executable
	}
	result, err := appguard.StartWithStatus(appguard.Spec{
		AIHomeDir:    handler.aiHomeDir,
		RootPID:      instance.PIDs[0],
		ProxyURL:     instance.ProxyURL,
		InstanceID:   instance.ID,
		DNS:          netguard.DNSMode(instance.DNSMode),
		ExtraPIDs:    extraPIDs,
		SiblingImage: siblingImage,
		LogPath:      logPath,
		StatusPath:   statusPath,
	})
	if err != nil {
		instance.GuardError = err.Error()
		_ = appsessions.New(handler.aiHomeDir).SetGuard(instance.ID, 0, "", instance.GuardError)
		return instance, instance.GuardError
	}
	instance.GuardPID = result.PID
	instance.GuardBackend = result.Backend
	instance.GuardActive = true
	instance.DNSMode = string(result.Status.DNSMode)
	instance.DNSAddr = result.Status.DNSAddr
	if err := appsessions.New(handler.aiHomeDir).SetGuard(instance.ID, result.PID, result.Backend, ""); err != nil {
		logGuardRecordFailure(instance.ID, instance.PIDs[0], result.PID)
		instance.GuardError = "记录 Guard 失败: " + err.Error()
		return instance, instance.GuardError
	}
	return instance, ""
}

func (handler *Handler) rememberProfile(
	app launcher.App,
	entry appproxyserve.Entry,
	proxyURL, selector, customURL string,
	proxyRequested bool,
	networkMode string,
	dns string,
	remember *bool,
) (*launchprofile.Profile, error) {
	if remember != nil && !*remember {
		return nil, nil
	}
	if handler.profiles == nil {
		return nil, nil
	}
	spec := netguard.ProxySpec{Kind: netguard.ProxyDirect}
	switch {
	case selector != "":
		spec = netguard.ProxySpec{Kind: netguard.ProxySelector, Selector: selector}
	case customURL != "":
		spec = netguard.ProxySpec{Kind: netguard.ProxyURL, URL: customURL}
	case proxyRequested:
		spec = netguard.ProxySpec{Kind: netguard.ProxyLocal}
	}
	if _, err := spec.Normalize(); err != nil {
		return nil, err
	}
	mode := netguard.Mode(networkMode)
	if mode == "" {
		if proxyURL != "" {
			mode = netguard.ModeCooperative
		} else {
			mode = netguard.ModeDirect
		}
	}
	profile, err := launchprofile.Remember(
		handler.aiHomeDir,
		netguard.Target{Provider: app.ID, Surface: "desktop"},
		netguard.Policy{Mode: mode, Proxy: spec, DNS: netguard.DNSMode(dns)},
		proxyURL,
		entry.Region,
	)
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

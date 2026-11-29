// Package webuiappsapi 提供本机应用列表与「只给本次实例挂代理」的启动接口。
//
// 应用目录来自 alt+space 工作台同一个 launcher.Service；这里只增加代理启动
// 语义，不维护第二份扫描或别名表。
package webuiappsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/appguard"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyhealth"
	"github.com/madou1217/ai_home/internal/runtime/appproxyregion"
	"github.com/madou1217/ai_home/internal/runtime/appproxyserve"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/launchflow"
	"github.com/madou1217/ai_home/internal/runtime/launchprofile"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/proxyendpoints"
)

const (
	// Path 是应用列表与启动的管理契约。
	//
	//	GET  /v1/management/webui/apps
	//	POST /v1/management/webui/apps/launch
	Path       = "/v1/management/webui/apps"
	LaunchPath = Path + "/launch"
	// DeskPath 是「应用看台」：已启动实例 + 代理状态 + 续约/结束。
	//
	//	GET  /v1/management/webui/apps/desk
	//	POST /v1/management/webui/apps/desk/renew
	//	POST /v1/management/webui/apps/desk/kill
	//	GET  /v1/management/webui/apps/desk/history
	//	POST /v1/management/webui/apps/desk/history/clear
	DeskPath             = Path + "/desk"
	DeskRenewPath        = DeskPath + "/renew"
	DeskKillPath         = DeskPath + "/kill"
	DeskHistoryPath      = DeskPath + "/history"
	DeskHistoryClearPath = DeskHistoryPath + "/clear"
	// DeskLogsPath returns the guard log tail for one instance.
	//
	//	GET /v1/management/webui/apps/desk/logs?id=<instanceId>
	DeskLogsPath = DeskPath + "/logs"
	// DeskAuditPath exports instance/guard evidence without credentials.
	//
	//	GET /v1/management/webui/apps/desk/audit[?id=<instanceId>]
	DeskAuditPath = DeskPath + "/audit"
	// DeskCleanupPath reaps guards/proxy entries of exited instances.
	//
	//	POST /v1/management/webui/apps/desk/cleanup
	DeskCleanupPath = DeskPath + "/cleanup"
	// DeskRestartPath restarts a non-strict instance with its remembered policy.
	//
	//	POST /v1/management/webui/apps/desk/restart  {"id":"..."}
	DeskRestartPath = DeskPath + "/restart"
	// ProfilePath reads the remembered launch configuration for one app.
	//
	//	GET /v1/management/webui/apps/profile?id=<appId>
	ProfilePath = Path + "/profile"
	// CapabilitiesPath reports the platform guard's enforced capabilities.
	//
	//	GET /v1/management/webui/apps/capabilities
	CapabilitiesPath = Path + "/capabilities"

	maxBodyBytes = 16 * 1024
)

// ErrInvalidDependencies 表示 Handler 缺少鉴权或应用目录端口。
var ErrInvalidDependencies = errors.New("本机应用接口依赖无效")

// Authorizer 是管理密钥鉴权端口。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// AppCatalog 是工作台的应用目录（排序、别名、frecency 全由它提供）。
type AppCatalog interface {
	List(ctx context.Context, options launcher.ListOptions) (launcher.ListResult, error)
}

// ProxyLauncher 启动一个带代理的独立应用实例。
type ProxyLauncher interface {
	OpenWithProxy(ctx context.Context, app launcher.App, options applaunch.ProxyOptions) (applaunch.ProxyMode, error)
}

// ProxyEntries starts/reuses temporary per-selector entries for app launches
// and manual reconnects.
type ProxyEntries interface {
	Ensure(ctx context.Context, selector string) (appproxyserve.Entry, error)
	EnsureOnPort(ctx context.Context, selector string, port int) (appproxyserve.Entry, error)
	RestartOnPort(ctx context.Context, selector string, port int) (appproxyserve.Entry, error)
	Stop(selector string)
}

// Dependencies 汇总 Handler 依赖。
type Dependencies struct {
	Authorizer   Authorizer
	Catalog      AppCatalog
	Launcher     ProxyLauncher
	ProxyEntries ProxyEntries
	AIHomeDir    string
}

// Handler 是本机应用接口的 HTTP 入站适配器。
type Handler struct {
	authorizer   Authorizer
	catalog      AppCatalog
	launcher     ProxyLauncher
	proxyEntries ProxyEntries
	aiHomeDir    string
	profiles     *launchprofile.Store
}

// NewHandler 创建 Handler。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Catalog == nil || dependencies.Launcher == nil {
		return nil, ErrInvalidDependencies
	}
	handler := &Handler{
		authorizer:   dependencies.Authorizer,
		catalog:      dependencies.Catalog,
		launcher:     dependencies.Launcher,
		proxyEntries: dependencies.ProxyEntries,
		aiHomeDir:    dependencies.AIHomeDir,
	}
	if strings.TrimSpace(dependencies.AIHomeDir) != "" {
		handler.profiles = launchprofile.New(dependencies.AIHomeDir)
	}
	return handler, nil
}

// ServeHTTP 处理列表与启动。
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil || !handler.authorizer.Authorized(request) {
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	switch strings.TrimRight(request.URL.Path, "/") {
	case Path:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.list(response, request)
	case LaunchPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.launch(response, request)
	case DeskPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.desk(response, request)
	case DeskRenewPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.renew(response, request)
	case DeskKillPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.kill(response, request)
	case DeskRestartPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.restart(response, request)
	case DeskCleanupPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.cleanup(response, request)
	case DeskAuditPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.auditExport(response, request)
	case DeskLogsPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.guardLogs(response, request)
	case DeskHistoryPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.history(response, request)
	case CapabilitiesPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "capabilities": netguard.DescribeCapabilities()})
	case ProfilePath:
		switch request.Method {
		case http.MethodGet:
			handler.profile(response, request)
		case http.MethodPut:
			handler.updateProfile(response, request)
		case http.MethodDelete:
			handler.deleteProfile(response, request)
		default:
			response.Header().Set("Allow", "GET, PUT, DELETE")
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		}
	case DeskHistoryClearPath:
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.clearHistory(response, request)
	default:
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "route_not_found"})
	}
}

func (handler *Handler) list(response http.ResponseWriter, request *http.Request) {
	result, err := handler.catalog.List(request.Context(), launcher.ListOptions{})
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "list_apps_failed", "message": err.Error()})
		return
	}
	apps := make([]appView, 0, len(result.Apps))
	for _, app := range result.Apps {
		apps = append(apps, viewFor(app))
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":          true,
		"platform":    result.Platform,
		"generatedAt": result.GeneratedAt,
		"apps":        apps,
	})
}

func (handler *Handler) launch(response http.ResponseWriter, request *http.Request) {
	var payload struct {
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
	decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload"})
		return
	}
	result, err := handler.catalog.List(request.Context(), launcher.ListOptions{})
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "list_apps_failed", "message": err.Error()})
		return
	}
	app, err := resolveApp(result.Apps, strings.TrimSpace(payload.ID), strings.TrimSpace(payload.Query))
	if err != nil {
		code := "app_not_found"
		if errors.Is(err, launcher.ErrQueryAmbiguous) {
			code = "app_ambiguous"
		}
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": code})
		return
	}
	if app.Kind == "uwp" {
		existing, listErr := appsessions.New(handler.aiHomeDir).List(request.Context())
		if listErr == nil {
			for _, instance := range existing {
				if instance.AppID == app.ID && instance.ActiveNow() {
					writeJSON(response, http.StatusConflict, map[string]any{
						"ok":         false,
						"error":      "app_single_instance",
						"message":    "该应用是单实例 UWP，已在运行；请先结束现有实例",
						"instanceId": instance.ID,
					})
					return
				}
			}
		}
	}
	selector := strings.TrimSpace(payload.ProxySelector)
	customURL := strings.TrimSpace(payload.ProxyURL)
	if selector != "" && customURL != "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "proxySelector 与 proxyUrl 只能指定一个"})
		return
	}
	networkMode := strings.TrimSpace(payload.NetworkMode)
	switch netguard.Mode(networkMode) {
	case "", netguard.ModeDirect, netguard.ModeCooperative, netguard.ModeStrict:
	default:
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "networkMode 必须是 direct / cooperative / strict_proxy"})
		return
	}
	dnsMode := netguard.DNSMode(strings.TrimSpace(payload.DNS))
	switch dnsMode {
	case netguard.DNSProxy, netguard.DNSBridge, netguard.DNSLocal:
	case "":
		dnsMode = netguard.DNSProxy
	default:
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "dns 必须是 proxy / doh_bridge / local"})
		return
	}
	entry := appproxyserve.Entry{}
	proxyURL := ""
	if payload.Proxy || selector != "" {
		if selector != "" {
			if handler.proxyEntries == nil {
				writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "proxy_entries_unavailable", "message": "临时节点/地区入口不可用"})
				return
			}
			ensured, entryErr := handler.proxyEntries.Ensure(request.Context(), selector)
			if entryErr != nil {
				writeJSON(response, http.StatusBadGateway, map[string]any{"ok": false, "error": "proxy_entry_failed", "message": entryErr.Error()})
				return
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
			writeJSON(response, http.StatusConflict, map[string]any{
				"ok":      false,
				"error":   "preflight_failed",
				"message": "严格隔离需要先选择代理；直连模式不能开启严格隔离",
			})
			return
		}
		if runtime.GOOS == "darwin" {
			if applaunch.ProxyModeFor(app) != applaunch.ProxyModeChromium {
				writeJSON(response, http.StatusConflict, map[string]any{
					"ok":          false,
					"error":       "guard_unavailable",
					"message":     "macOS 严格隔离目前只支持 Chromium/Electron 应用（sandbox-exec）",
					"canContinue": false,
				})
				return
			}
			sandboxGUI = true
		} else if err := appguard.Available(appguard.Spec{AIHomeDir: handler.aiHomeDir}); err != nil {
			writeJSON(response, http.StatusConflict, map[string]any{
				"ok":          false,
				"error":       "guard_unavailable",
				"message":     "NetGuard 不可用：" + err.Error(),
				"canContinue": false,
			})
			return
		}
	}
	if proxyURL != "" {
		health, detail := appproxyhealth.CheckTunnel(request.Context(), proxyURL)
		if health != "ok" {
			if !payload.Force {
				writeJSON(response, http.StatusConflict, map[string]any{
					"ok":      false,
					"error":   "preflight_failed",
					"message": "代理入口不可用：" + detail,
					"preflight": map[string]any{
						"proxyUrl": proxyURL,
						"health":   health,
						"detail":   detail,
					},
				})
				return
			}
			preflightWarning = "代理入口不可用（已按请求继续）：" + detail
		}
	}
	if len(payload.Arguments) > 16 {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "arguments 过多"})
		return
	}
	extraArgs := make([]string, 0, len(payload.Arguments))
	for _, argument := range payload.Arguments {
		argument = strings.TrimSpace(argument)
		if argument == "" || len(argument) > 1024 || strings.ContainsAny(argument, "\r\n\x00") {
			writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "arguments 含非法值"})
			return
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
		probeCtx, cancel := context.WithTimeout(request.Context(), 5*time.Second)
		egressIP, _ = appproxyhealth.EgressIP(probeCtx, proxyURL)
		cancel()
	}
	mode, err := handler.launcher.OpenWithProxy(request.Context(), app, launchOptions)
	if err != nil {
		if earlyGuardPID != 0 {
			appguard.StopInstance(handler.aiHomeDir, earlyGuardInstanceID, earlyGuardPID)
		}
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "launch_failed", "message": err.Error()})
		return
	}
	instance, recordErr := launchflow.Record(request.Context(), launchflow.Options{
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
		if earlyGuardPID != 0 {
			appguard.StopInstance(handler.aiHomeDir, earlyGuardInstanceID, earlyGuardPID)
		}
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "record_failed", "message": recordErr.Error()})
		return
	}
	instance.DNSMode = string(dnsMode)
	guardWarning := ""
	if strictMode {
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
				instance.GuardError = err.Error()
				guardWarning = "记录预挂 Guard 失败: " + err.Error()
			}
		default:
			instance, guardWarning = handler.startGuard(instance)
		}
	}
	dnsName := string(dnsMode)
	profile, profileErr := handler.rememberProfile(request, app, entry, proxyURL, selector, customURL, payload.Proxy, networkMode, dnsName, payload.Remember)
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
	writeJSON(response, http.StatusOK, responsePayload)
}

func (handler *Handler) profile(response http.ResponseWriter, request *http.Request) {
	if handler.profiles == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "profile_store_unavailable"})
		return
	}
	appID := strings.TrimSpace(request.URL.Query().Get("id"))
	if appID == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "缺少 id"})
		return
	}
	target := netguard.Target{
		Provider:     appID,
		Surface:      "desktop",
		AccountRef:   strings.TrimSpace(request.URL.Query().Get("accountRef")),
		InstanceSlot: strings.TrimSpace(request.URL.Query().Get("instanceSlot")),
	}
	profile, found, err := handler.profiles.Get(target)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "profile_read_failed", "message": err.Error()})
		return
	}
	if !found {
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "profile": nil})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "profile": profile})
}

// updateProfile edits the remembered network policy for one app target. It
// never touches credentials; the proxy spec is re-resolved on the next launch.
func (handler *Handler) updateProfile(response http.ResponseWriter, request *http.Request) {
	if handler.profiles == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "profile_store_unavailable"})
		return
	}
	var payload struct {
		ID            string `json:"id"`
		AppID         string `json:"appId"`
		AccountRef    string `json:"accountRef"`
		InstanceSlot  string `json:"instanceSlot"`
		NetworkMode   string `json:"networkMode"`
		ProxySelector string `json:"proxySelector"`
		ProxyURL      string `json:"proxyUrl"`
	}
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "请求体不是合法 JSON"})
		return
	}
	provider := strings.TrimSpace(payload.AppID)
	if provider == "" {
		provider = strings.TrimSpace(payload.ID)
	}
	if provider == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "缺少 id/appId"})
		return
	}
	mode := netguard.Mode(strings.TrimSpace(payload.NetworkMode))
	switch mode {
	case netguard.ModeDirect, netguard.ModeCooperative, netguard.ModeStrict:
	default:
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "networkMode 必须是 direct / cooperative / strict_proxy"})
		return
	}
	selector := strings.TrimSpace(payload.ProxySelector)
	customURL := strings.TrimSpace(payload.ProxyURL)
	if selector != "" && customURL != "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "proxySelector 与 proxyUrl 只能指定一个"})
		return
	}
	target := netguard.Target{Provider: provider, Surface: "desktop", AccountRef: strings.TrimSpace(payload.AccountRef), InstanceSlot: strings.TrimSpace(payload.InstanceSlot)}
	profile, _, err := handler.profiles.Get(target)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "profile_read_failed", "message": err.Error()})
		return
	}
	profile.Target = target
	profile.Policy.Mode = mode
	switch {
	case selector != "":
		profile.Policy.Proxy = netguard.ProxySpec{Kind: netguard.ProxySelector, Selector: selector}
	case customURL != "":
		profile.Policy.Proxy = netguard.ProxySpec{Kind: netguard.ProxyURL, URL: customURL}
	case mode == netguard.ModeDirect:
		profile.Policy.Proxy = netguard.ProxySpec{Kind: netguard.ProxyDirect}
	}
	if profile.Policy.DNS == "" {
		profile.Policy.DNS = netguard.DNSProxy
	}
	profile.UpdatedAt = time.Now().UnixMilli()
	saved, err := handler.profiles.Put(profile)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "profile_write_failed", "message": err.Error()})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "profile": saved})
}

// deleteProfile forgets the remembered launch configuration for one target.
func (handler *Handler) deleteProfile(response http.ResponseWriter, request *http.Request) {
	if handler.profiles == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "profile_store_unavailable"})
		return
	}
	appID := strings.TrimSpace(request.URL.Query().Get("id"))
	if appID == "" {
		appID = strings.TrimSpace(request.URL.Query().Get("appId"))
	}
	if appID == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "缺少 id"})
		return
	}
	target := netguard.Target{Provider: appID, Surface: "desktop", AccountRef: strings.TrimSpace(request.URL.Query().Get("accountRef")), InstanceSlot: strings.TrimSpace(request.URL.Query().Get("instanceSlot"))}
	if err := handler.profiles.Delete(target); err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "profile_delete_failed", "message": err.Error()})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true})
}

// restart kills one non-strict instance and launches it again with the same
// remembered policy. Strict instances are refused because their guard must be
// re-attached before the app runs (the launch path owns that sequencing).
func (handler *Handler) restart(response http.ResponseWriter, request *http.Request) {
	var payload struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes)).Decode(&payload); err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload"})
		return
	}
	id := strings.TrimSpace(payload.ID)
	if id == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "缺少 id"})
		return
	}
	instances, err := appsessions.New(handler.aiHomeDir).List(request.Context())
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "restart_failed", "message": err.Error()})
		return
	}
	var current *appsessions.Instance
	for index := range instances {
		if instances[index].ID == id {
			current = &instances[index]
			break
		}
	}
	if current == nil {
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "instance_not_found"})
		return
	}
	if !current.ActiveNow() {
		writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "instance_not_running", "message": "实例已退出，不能重启"})
		return
	}
	target := netguard.Target{Provider: current.AppID, Surface: "desktop"}
	policy := netguard.Policy{Mode: netguard.ModeCooperative, Proxy: netguard.ProxySpec{Kind: netguard.ProxyDirect}, DNS: netguard.DNSProxy}
	if handler.profiles != nil {
		if profile, found, readErr := handler.profiles.Get(target); readErr == nil && found {
			policy = profile.Policy
		}
	}
	if policy.Mode == netguard.ModeStrict {
		writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "strict_restart_unsupported", "message": "严格模式实例请从启动表单重新启动（需要先挂 Guard）"})
		return
	}
	result, listErr := handler.catalog.List(request.Context(), launcher.ListOptions{})
	if listErr != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "catalog_failed", "message": listErr.Error()})
		return
	}
	app, resolveErr := resolveApp(result.Apps, current.AppID, "")
	if resolveErr != nil {
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "app_not_found", "message": "应用不在当前目录"})
		return
	}
	proxyURL := ""
	switch policy.Proxy.Kind {
	case netguard.ProxyURL:
		proxyURL = strings.TrimSpace(policy.Proxy.URL)
	case netguard.ProxyLocal:
		proxyURL = applaunch.DefaultProxyURL(handler.aiHomeDir)
	case netguard.ProxySelector:
		if handler.proxyEntries == nil {
			writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "proxy_entries_unavailable"})
			return
		}
		entry, ensureErr := handler.proxyEntries.Ensure(request.Context(), policy.Proxy.Selector)
		if ensureErr != nil {
			writeJSON(response, http.StatusBadGateway, map[string]any{"ok": false, "error": "proxy_entry_failed", "message": ensureErr.Error()})
			return
		}
		proxyURL = entry.URL
	}
	if _, killErr := appsessions.New(handler.aiHomeDir).Kill(request.Context(), []string{id}); killErr != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "kill_failed", "message": killErr.Error()})
		return
	}
	mode, launchErr := handler.launcher.OpenWithProxy(request.Context(), app, applaunch.ProxyOptions{
		URL:         proxyURL,
		AIHomeDir:   handler.aiHomeDir,
		ProfileDir:  applaunch.ProfileDir(app, proxyURL, handler.aiHomeDir),
		Independent: true,
	})
	if launchErr != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "launch_failed", "message": launchErr.Error()})
		return
	}
	instance := appsessions.NewInstance(app, appsessions.ExecutableFor(app), applaunch.ProfileDir(app, proxyURL, handler.aiHomeDir), proxyURL, string(mode))
	instance.ProxyCountry, instance.ProxyCity, instance.ProxyRegion = appproxyregion.Resolve(request.Context(), handler.aiHomeDir, proxyURL)
	instance, recordErr := appsessions.New(handler.aiHomeDir).Add(request.Context(), instance)
	if recordErr != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "record_failed", "message": recordErr.Error()})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "instance": instance})
}

// cleanup triggers the store refresh, which stops guards and proxy entries of
// instances that already exited, and reports the resulting counts.
func (handler *Handler) cleanup(response http.ResponseWriter, request *http.Request) {
	instances, err := appsessions.New(handler.aiHomeDir).List(request.Context())
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "cleanup_failed", "message": err.Error()})
		return
	}
	active, history := appsessions.SplitActive(instances)
	guardsActive := 0
	for _, instance := range active {
		if instance.GuardPID > 0 {
			guardsActive++
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":               true,
		"activeInstances":  len(active),
		"historyInstances": len(history),
		"guardsActive":     guardsActive,
		"checkedAtMs":      time.Now().UnixMilli(),
	})
}

// sanitizedProxyURL removes credentials embedded in a proxy URL before it is
// exported as evidence.
func sanitizedProxyURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	parsed.User = nil
	return parsed.String()
}

// auditExport returns the durable facts the desk knows about instances, with
// proxy credentials stripped. It is the evidence surface for a postmortem.
func (handler *Handler) auditExport(response http.ResponseWriter, request *http.Request) {
	id := strings.TrimSpace(request.URL.Query().Get("id"))
	if id != "" && !validInstanceID(id) {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "id 无效"})
		return
	}
	instances, err := appsessions.New(handler.aiHomeDir).List(request.Context())
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "audit_read_failed", "message": err.Error()})
		return
	}
	exported := make([]map[string]any, 0, len(instances))
	for _, instance := range instances {
		if id != "" && instance.ID != id {
			continue
		}
		exported = append(exported, map[string]any{
			"id":            instance.ID,
			"appId":         instance.AppID,
			"name":          instance.Name,
			"status":        instance.Status,
			"proxied":       instance.Proxied,
			"proxyUrl":      sanitizedProxyURL(instance.ProxyURL),
			"proxySelector": instance.ProxySelector,
			"proxyRegion":   instance.ProxyRegion,
			"egressIp":      instance.EgressIP,
			"guardPid":      instance.GuardPID,
			"guardBackend":  instance.GuardBackend,
			"guardActive":   instance.GuardActive,
			"guardError":    instance.GuardError,
			"dnsMode":       instance.DNSMode,
			"dnsAddr":       instance.DNSAddr,
			"startedAtMs":   instance.StartedAtMs,
			"exitedAtMs":    instance.ExitedAtMs,
		})
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":           true,
		"exportedAtMs": time.Now().UnixMilli(),
		"instances":    exported,
	})
}

// validInstanceID rejects anything that could leave the guard log directory.
func validInstanceID(id string) bool {
	if id == "" || len(id) > 128 || strings.Contains(id, "..") {
		return false
	}
	for _, symbol := range id {
		switch {
		case symbol >= 'a' && symbol <= 'z', symbol >= 'A' && symbol <= 'Z',
			symbol >= '0' && symbol <= '9', symbol == '-', symbol == '_', symbol == '.':
		default:
			return false
		}
	}
	return true
}

// guardLogs returns the tail of the guard log for one instance. It only reads
// files whose name is derived from a validated instance id / guard pid inside
// <aiHome>/logs/app-guard.
func (handler *Handler) guardLogs(response http.ResponseWriter, request *http.Request) {
	id := strings.TrimSpace(request.URL.Query().Get("id"))
	if !validInstanceID(id) {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "id 无效"})
		return
	}
	directory := filepath.Join(handler.aiHomeDir, "logs", "app-guard")
	candidates := []string{filepath.Join(directory, id+".log")}
	instances, err := appsessions.New(handler.aiHomeDir).List(request.Context())
	if err == nil {
		for _, instance := range instances {
			if instance.ID == id && instance.GuardPID > 0 {
				candidates = append(candidates, filepath.Join(directory, fmt.Sprintf("early-%d.log", instance.GuardPID)))
			}
		}
	}
	const limit = 64 * 1024
	for _, candidate := range candidates {
		file, openErr := os.Open(candidate)
		if openErr != nil {
			continue
		}
		info, statErr := file.Stat()
		if statErr != nil || info.IsDir() {
			_ = file.Close()
			continue
		}
		offset := int64(0)
		if info.Size() > limit {
			offset = info.Size() - limit
		}
		payload := make([]byte, info.Size()-offset)
		_, readErr := file.ReadAt(payload, offset)
		_ = file.Close()
		if readErr != nil && readErr != io.EOF {
			continue
		}
		writeJSON(response, http.StatusOK, map[string]any{
			"ok":        true,
			"logPath":   filepath.Base(candidate),
			"content":   string(payload),
			"truncated": offset > 0,
		})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "logPath": "", "content": "", "truncated": false})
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
		appguard.StopInstance(handler.aiHomeDir, result.InstanceID, result.PID)
		instance.GuardPID = 0
		instance.GuardBackend = ""
		instance.GuardActive = false
		instance.GuardError = "记录 Guard 失败: " + err.Error()
		return instance, instance.GuardError
	}
	return instance, ""
}

func (handler *Handler) rememberProfile(
	request *http.Request,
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

func (handler *Handler) desk(response http.ResponseWriter, request *http.Request) {
	view, err := handler.deskView(request)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "desk_failed", "message": err.Error()})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "desk": view})
}

type deskView struct {
	Instances []appsessions.Instance `json:"instances"`
	// HistoryCount lets the desk label the history switch without shipping the
	// full history on every poll; rows are fetched lazily.
	HistoryCount int                 `json:"historyCount"`
	Proxy        proxycontrol.Status `json:"proxy"`
	ProxyError   string              `json:"proxyError,omitempty"`
}

func (handler *Handler) deskView(request *http.Request) (deskView, error) {
	instances, err := appsessions.New(handler.aiHomeDir).List(request.Context())
	if err != nil {
		return deskView{}, err
	}
	instances = appproxyregion.Enrich(request.Context(), instances, handler.aiHomeDir)
	active, history := appsessions.SplitActive(instances)
	active = appproxyhealth.Enrich(request.Context(), active)
	view := deskView{
		Instances:    active,
		HistoryCount: len(history),
	}
	client, loadErr := proxycontrol.Load(handler.aiHomeDir)
	if loadErr != nil {
		view.ProxyError = loadErr.Error()
		return view, nil
	}
	status, statusErr := client.Status(request.Context())
	if statusErr != nil {
		view.ProxyError = statusErr.Error()
		view.Proxy = status
		return view, nil
	}
	view.Proxy = status
	view.Proxy.HTTPURL = stripURLUserinfo(status.HTTPURL)
	view.Proxy.SOCKS5URL = stripURLUserinfo(status.SOCKS5URL)
	return view, nil
}

func stripURLUserinfo(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return raw
	}
	parsed.User = nil
	return parsed.String()
}

// renew manually reconnects the selected app proxies.
//
// Temporary node/region entries are restarted on the port the already-running
// app was launched with; the resident 6152 entry is renewed through its control
// API. Custom URL proxies cannot be renewed by AIH and report a clear error.
func (handler *Handler) renew(response http.ResponseWriter, request *http.Request) {
	var payload struct {
		IDs []string `json:"ids"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes)).Decode(&payload)
	store := appsessions.New(handler.aiHomeDir)
	instances, err := store.List(request.Context())
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "desk_failed", "message": err.Error()})
		return
	}
	wanted := make(map[string]struct{}, len(payload.IDs))
	for _, id := range payload.IDs {
		wanted[strings.TrimSpace(id)] = struct{}{}
	}
	selected := make([]appsessions.Instance, 0, len(instances))
	for _, instance := range instances {
		if !instance.Proxied || !instance.ActiveNow() {
			continue
		}
		if len(wanted) > 0 {
			if _, ok := wanted[instance.ID]; !ok {
				continue
			}
		}
		selected = append(selected, instance)
	}
	if len(selected) == 0 {
		writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "app_not_proxied", "message": "选中的应用没有使用代理"})
		return
	}

	client, _ := proxycontrol.Load(handler.aiHomeDir)
	residentStatus := proxycontrol.Status{}
	residentMatches := func(proxyURL string) bool {
		if client == nil {
			return false
		}
		status, statusErr := client.Status(request.Context())
		if statusErr != nil && status.HTTPURL == "" {
			return false
		}
		residentStatus = status
		return sameProxyEndpoint(status.HTTPURL, proxyURL)
	}

	type selectorGroup struct {
		selector  string
		port      int
		instances []appsessions.Instance
	}
	selectors := make(map[string]*selectorGroup)
	residentSelected := false
	errorsList := make([]string, 0)
	for _, instance := range selected {
		selector := strings.TrimSpace(instance.ProxySelector)
		if selector == "" {
			// Legacy entries launched with --proxy-url: the published endpoint
			// metadata now carries the selector the serve process was started
			// with, so the same port can be restored without guessing.
			if info, ok := proxyendpoints.Lookup(handler.aiHomeDir, instance.ProxyURL); ok {
				selector = strings.TrimSpace(info.Selector)
			}
		}
		switch strings.ToLower(selector) {
		case "", "auto", "pool":
			selector = ""
		}
		if selector != "" {
			port := proxyPort(instance.ProxyURL)
			if port <= 0 {
				errorsList = append(errorsList, instance.Name+"：代理地址缺少端口，请重新启动应用")
				continue
			}
			key := selector + "|" + strconv.Itoa(port)
			group := selectors[key]
			if group == nil {
				group = &selectorGroup{selector: selector, port: port}
				selectors[key] = group
			}
			group.instances = append(group.instances, instance)
			continue
		}
		if residentMatches(instance.ProxyURL) {
			residentSelected = true
			continue
		}
		errorsList = append(errorsList, instance.Name+"：自定义代理 URL 无法由 AIH 重连，请重新启动应用")
	}

	renewed := 0
	for _, group := range selectors {
		if handler.proxyEntries == nil {
			errorsList = append(errorsList, "临时节点/地区入口不可用")
			break
		}
		entry, ensureErr := handler.proxyEntries.RestartOnPort(request.Context(), group.selector, group.port)
		if ensureErr != nil {
			errorsList = append(errorsList, group.selector+":"+strconv.Itoa(group.port)+"："+ensureErr.Error())
			continue
		}
		for _, instance := range group.instances {
			if updateErr := store.SetProxyEntry(request.Context(), instance.ID, appsessions.ProxyEntry{
				URL:      entry.URL,
				Selector: group.selector,
				Country:  entry.Country,
				City:     entry.CityCode,
				Region:   entry.Region,
				PID:      entry.PID,
			}); updateErr != nil {
				errorsList = append(errorsList, instance.Name+"："+updateErr.Error())
				continue
			}
			renewed++
		}
	}
	if residentSelected {
		if client == nil {
			errorsList = append(errorsList, "本机代理入口未运行")
		} else {
			status, renewErr := client.Renew(request.Context())
			if renewErr != nil {
				errorsList = append(errorsList, "本机代理入口："+renewErr.Error())
			} else {
				residentStatus = status
				renewed++
			}
		}
	}
	if renewed == 0 {
		writeJSON(response, http.StatusBadGateway, map[string]any{"ok": false, "error": "renew_failed", "message": strings.Join(errorsList, "；"), "errors": errorsList})
		return
	}
	view, viewErr := handler.deskView(request)
	result := map[string]any{"ok": true, "proxy": residentStatus, "renewed": renewed}
	if len(errorsList) > 0 {
		result["errors"] = errorsList
	}
	if viewErr == nil {
		result["desk"] = view
	}
	writeJSON(response, http.StatusOK, result)
}

func sameProxyEndpoint(left, right string) bool {
	a, err := url.Parse(strings.TrimSpace(left))
	if err != nil || a == nil || a.Host == "" {
		return false
	}
	b, err := url.Parse(strings.TrimSpace(right))
	if err != nil || b == nil || b.Host == "" {
		return false
	}
	return strings.EqualFold(a.Host, b.Host)
}

func proxyPort(raw string) int {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint == nil || endpoint.Port() == "" {
		return 0
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

func (handler *Handler) kill(response http.ResponseWriter, request *http.Request) {
	var payload struct {
		IDs []string `json:"ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes)).Decode(&payload) != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload"})
		return
	}
	results, err := appsessions.New(handler.aiHomeDir).Kill(request.Context(), payload.IDs)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "kill_failed", "message": err.Error()})
		return
	}
	view, viewErr := handler.deskView(request)
	payloadOut := map[string]any{"ok": true, "results": results}
	if viewErr == nil {
		payloadOut["desk"] = view
	}
	writeJSON(response, http.StatusOK, payloadOut)
}

func (handler *Handler) history(response http.ResponseWriter, request *http.Request) {
	history, err := appsessions.New(handler.aiHomeDir).History(request.Context())
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "history_failed", "message": err.Error()})
		return
	}
	history = appproxyregion.Enrich(request.Context(), history, handler.aiHomeDir)
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "instances": history})
}

// clearHistory removes exited records without touching processes.
func (handler *Handler) clearHistory(response http.ResponseWriter, request *http.Request) {
	var payload struct {
		IDs []string `json:"ids"`
	}
	if request.Body != nil && request.ContentLength != 0 {
		if json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBodyBytes)).Decode(&payload) != nil {
			writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload"})
			return
		}
	}
	removed, err := appsessions.New(handler.aiHomeDir).RemoveHistory(request.Context(), payload.IDs)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "clear_history_failed", "message": err.Error()})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

func resolveApp(apps []launcher.App, id, query string) (launcher.App, error) {
	if id != "" {
		for _, app := range apps {
			if app.ID == id {
				return app, nil
			}
		}
		return launcher.App{}, launcher.ErrNotFound
	}
	return launcher.ResolveQuery(apps, query)
}

// appView 是 WebUI 需要的稳定投影；不返回内部 DesktopID/Exec。
type appView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Subtitle   string `json:"subtitle,omitempty"`
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Icon       string `json:"icon,omitempty"`
	Terminal   bool   `json:"terminal,omitempty"`
	ProxyMode  string `json:"proxyMode"`
	ProxyLabel string `json:"proxyLabel"`
}

func viewFor(app launcher.App) appView {
	mode := applaunch.ProxyModeFor(app)
	return appView{
		ID:         app.ID,
		Name:       app.Name,
		Subtitle:   app.Subtitle,
		Path:       app.Path,
		Kind:       string(app.Kind),
		Icon:       app.Icon,
		Terminal:   app.Terminal,
		ProxyMode:  string(mode),
		ProxyLabel: mode.Label(),
	}
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

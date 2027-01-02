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
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyserve"
	"github.com/madou1217/ai_home/internal/runtime/launchprofile"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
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
	ProfileSelector(context.Context, string) (string, error)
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
	readOnly     bool
	maintenance  atomic.Bool
	ledger       deskLedger
	reads        deskReads
	commands     deskCommands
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
	started := time.Now()
	if handler == nil || handler.authorizer == nil || !handler.authorizer.Authorized(request) {
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	path := strings.TrimRight(request.URL.Path, "/")
	switch path {
	case LaunchPath, DeskRestartPath, DeskRenewPath, DeskKillPath, DeskCleanupPath, DeskHistoryClearPath:
		handler.command(response, request, path)
	case Path:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.list(response, request)
	case DeskPath, DeskHistoryPath, DeskAuditPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.readDesk(response, request, path, started)
	case DeskLogsPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.guardLogs(response, request)
	case DeskInspectPath:
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		handler.inspectInstance(response, request)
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
	default:
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "route_not_found"})
	}
}

func (handler *Handler) list(response http.ResponseWriter, request *http.Request) {
	result, err := handler.catalog.List(request.Context(), launcher.ListOptions{Refresh: request.URL.Query().Get("refresh") == "1"})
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
	var invalid *launchprofile.InvalidProfileError
	if errors.As(err, &invalid) {
		writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "profile_invalid", "message": invalid.Error(), "profileVersion": invalid.Version})
		return
	}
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
		ID             string `json:"id"`
		AppID          string `json:"appId"`
		AccountRef     string `json:"accountRef"`
		InstanceSlot   string `json:"instanceSlot"`
		NetworkMode    string `json:"networkMode"`
		DNS            string `json:"dns"`
		ProfileVersion *int64 `json:"profileVersion"`
		ProxySelector  string `json:"proxySelector"`
		ProxyURL       string `json:"proxyUrl"`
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
	if strings.TrimSpace(payload.NetworkMode) == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "缺少 networkMode"})
		return
	}
	policy, err := launchprofile.DesktopPolicy(payload.NetworkMode, payload.DNS, false, payload.ProxySelector, payload.ProxyURL)
	if err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": err.Error()})
		return
	}
	if policy.Mode != netguard.ModeDirect {
		result, listErr := handler.catalog.List(request.Context(), launcher.ListOptions{})
		if listErr != nil {
			writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "list_apps_failed", "message": listErr.Error()})
			return
		}
		if app, err := resolveApp(result.Apps, provider, ""); err == nil {
			if applaunch.ProxyModeFor(app) == applaunch.ProxyModeSystem {
				writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "system_network_required", "message": applaunch.ErrSystemNetwork.Error()})
				return
			}
			if reason := applaunch.StrictUnavailable(app); policy.Mode == netguard.ModeStrict && reason != "" {
				writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "guard_unavailable", "message": reason})
				return
			}
		}
	}
	target := netguard.Target{Provider: provider, Surface: "desktop", AccountRef: strings.TrimSpace(payload.AccountRef), InstanceSlot: strings.TrimSpace(payload.InstanceSlot)}
	profile, _, err := handler.profiles.Get(target)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "profile_read_failed", "message": err.Error()})
		return
	}
	if payload.ProfileVersion != nil && profile.UpdatedAt != *payload.ProfileVersion {
		writeJSON(response, http.StatusConflict, profileChanged().body)
		return
	}
	profile.Target = target
	if payload.DNS == "" && profile.Policy.DNS == netguard.DNSBridge && policy.Mode == netguard.ModeStrict {
		policy.DNS = netguard.DNSBridge
		if err := launchprofile.ValidateDesktopPolicy(policy); err != nil {
			writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": err.Error()})
			return
		}
	}
	if policy.Proxy.Kind == netguard.ProxySelector {
		if handler.proxyEntries == nil {
			writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "proxy_entries_unavailable"})
			return
		}
		policy.Proxy.Selector, err = handler.proxyEntries.ProfileSelector(request.Context(), policy.Proxy.Selector)
		if err != nil {
			writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_proxy_selector", "message": err.Error()})
			return
		}
	}
	profile.Policy = policy
	saved, err := handler.profiles.Put(profile)
	if errors.Is(err, launchprofile.ErrChanged) {
		writeJSON(response, http.StatusConflict, profileChanged().body)
		return
	}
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
	var version *int64
	if raw := request.URL.Query().Get("profileVersion"); raw != "" {
		expected, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload"})
			return
		}
		version = &expected
	}
	if err := handler.profiles.Delete(target, version); errors.Is(err, launchprofile.ErrChanged) {
		writeJSON(response, http.StatusConflict, profileChanged().body)
		return
	} else if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]any{"ok": false, "error": "profile_delete_failed", "message": err.Error()})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true})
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
	instances, err := handler.quickSnapshot(request.Context())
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

type deskView struct {
	ReadOnly  bool           `json:"readOnly,omitempty"`
	Instances []deskInstance `json:"instances"`
	// HistoryCount lets the desk label the history switch without shipping the
	// full history on every poll; rows are fetched lazily.
	HistoryCount int                 `json:"historyCount"`
	Proxy        proxycontrol.Status `json:"proxy"`
	ProxyError   string              `json:"proxyError,omitempty"`
}

func stripURLUserinfo(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return raw
	}
	parsed.User = nil
	return parsed.String()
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
	StrictUnavailable string   `json:"strictUnavailable,omitempty"`
	Aliases           []string `json:"aliases,omitempty"`
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Subtitle          string   `json:"subtitle,omitempty"`
	Path              string   `json:"path"`
	Kind              string   `json:"kind"`
	Icon              string   `json:"icon,omitempty"`
	Terminal          bool     `json:"terminal,omitempty"`
	ProxyMode         string   `json:"proxyMode"`
	ProxyLabel        string   `json:"proxyLabel"`
}

func viewFor(app launcher.App) appView {
	mode := applaunch.ProxyModeFor(app)
	return appView{
		StrictUnavailable: applaunch.StrictUnavailable(app),
		Aliases:           app.Aliases,
		ID:                app.ID,
		Name:              app.Name,
		Subtitle:          app.Subtitle,
		Path:              app.Path,
		Kind:              string(app.Kind),
		Icon:              app.Icon,
		Terminal:          app.Terminal,
		ProxyMode:         string(mode),
		ProxyLabel:        mode.Label(),
	}
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

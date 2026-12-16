//go:build windows

package systemproxy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	windowsInternetSettingsKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	windowsServiceName         = "WinINET (current user)"
	windowsRegCommand          = "reg.exe"

	internetOptionRefresh         = 37
	internetOptionSettingsChanged = 39
)

var internetSetOptionW = syscall.NewLazyDLL("wininet.dll").NewProc("InternetSetOptionW")

type windowsBackend struct{}

func currentBackend() backend {
	return windowsBackend{}
}

func (windowsBackend) scope() string {
	return ScopeWindowsWinINET
}

func (backend windowsBackend) capture(ctx context.Context, run runner) (Snapshot, error) {
	state, err := readWindowsServiceState(ctx, run)
	if err != nil {
		return Snapshot{}, err
	}
	snapshot := emptySnapshot(ScopeWindowsWinINET)
	snapshot.Services = append(snapshot.Services, state)
	return snapshot, nil
}

func (windowsBackend) listServices(context.Context, runner) ([]Service, error) {
	// WinINET proxy settings are per user, not per network adapter. The single
	// scope is always available without administrator rights.
	return []Service{{Name: windowsServiceName, Enabled: true}}, nil
}

func (backend windowsBackend) apply(ctx context.Context, run runner, options ApplyOptions) (Result, error) {
	if options.Service != "" && options.Service != windowsServiceName {
		return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, fmt.Errorf(
			"systemproxy: service %q is not the WinINET scope %q: %w",
			options.Service, windowsServiceName, ErrServiceNotFound,
		)
	}
	if options.HTTP.Authenticated() || options.HTTPS.Authenticated() {
		return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, fmt.Errorf(
			"systemproxy: WinINET registry settings cannot store proxy credentials: %w", ErrAuthUnsupported,
		)
	}

	current, err := readWindowsServiceState(ctx, run)
	if err != nil {
		return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, err
	}

	if err := checkExpected(current, options.expected); err != nil {
		return Result{}, err
	}
	desiredHTTP := ProxyState{Enabled: true, Host: options.HTTP.Host, Port: options.HTTP.Port}
	desiredHTTPS := ProxyState{Enabled: true, Host: options.HTTPS.Host, Port: options.HTTPS.Port}

	changes := newPlan("apply", ScopeWindowsWinINET)
	addWindowsProxySteps(changes, current, true, windowsProxyServerValue(desiredHTTP, desiredHTTPS))
	addWindowsBypassSteps(changes, current.Bypass, options.Bypass)
	if !changes.empty() {
		changes.addAction(windowsServiceName, ActionNotifySettingsChanged,
			"broadcast WinINET settings change to running processes", notifyWindowsInternetSettings)
	}
	return changes.execute(ctx, run, options.DryRun)
}

func (backend windowsBackend) restore(ctx context.Context, run runner, snapshot Snapshot, options RestoreOptions) (Result, error) {
	targets, err := restoreTargets(snapshot, options)
	if err != nil {
		return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, err
	}
	changes := newPlan("restore", ScopeWindowsWinINET)
	for _, target := range targets {
		if target.Service != windowsServiceName {
			return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, fmt.Errorf(
				"systemproxy: snapshot service %q is not the WinINET scope %q: %w",
				target.Service, windowsServiceName, ErrServiceNotFound,
			)
		}
		if authRequired(target) {
			return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, fmt.Errorf(
				"systemproxy: snapshot service %q used proxy authentication whose password was not captured: %w",
				target.Service, ErrAuthNotRestorable,
			)
		}
		current, err := readWindowsServiceState(ctx, run)
		if err != nil {
			return Result{Platform: runtime.GOOS, Scope: ScopeWindowsWinINET}, err
		}
		if err := checkExpected(current, options.expected); err != nil {
			return Result{}, err
		}
		server := target.WinServer
		if server == "" {
			server = windowsProxyServerValue(target.HTTP, target.HTTPS)
		}
		if server != "" && !restorableWindowsServer(server) {
			return Result{}, ErrUnsupportedScope
		}
		addWindowsProxySteps(changes, current, target.HTTP.Enabled || target.HTTPS.Enabled, server)
		addWindowsBypassSteps(changes, current.Bypass, target.Bypass)
	}
	if !changes.empty() {
		changes.addAction(windowsServiceName, ActionNotifySettingsChanged,
			"broadcast WinINET settings change to running processes", notifyWindowsInternetSettings)
	}
	return changes.execute(ctx, run, options.DryRun)
}

// Typed reads distinguish absent values from unreadable keys and avoid the
// lossy console encoding / whitespace normalization of reg.exe query.
func readWindowsServiceState(ctx context.Context, _ runner) (ServiceState, error) {
	state := newServiceState(windowsServiceName, "", "")
	if err := ctx.Err(); err != nil {
		return ServiceState{}, err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, strings.TrimPrefix(windowsInternetSettingsKey, `HKCU\`), registry.QUERY_VALUE)
	if err != nil {
		return ServiceState{}, fmt.Errorf("WinINET: %w: %w", ErrDetectFailed, err)
	}
	defer key.Close()
	var enabled bool
	for _, name := range []string{"ProxyEnable", "AutoDetect"} {
		v, typ, err := key.GetIntegerValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil || typ != registry.DWORD || v > 1 {
			return ServiceState{}, fmt.Errorf("WinINET %s: %w", name, ErrDetectFailed)
		}
		if name == "ProxyEnable" {
			enabled = v == 1
		} else if v == 1 {
			state.OtherProxy = "WinINET 自动发现"
		}
	}
	for _, name := range []string{"AutoConfigURL", "ProxyOverride", "ProxyServer"} {
		v, typ, err := key.GetStringValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil || typ != registry.SZ {
			return ServiceState{}, fmt.Errorf("WinINET %s: %w", name, ErrDetectFailed)
		}
		switch name {
		case "AutoConfigURL":
			if v != "" {
				state.OtherProxy = "WinINET PAC 配置"
			}
		case "ProxyOverride":
			state.Bypass = parseWindowsOverrides(v)
		case "ProxyServer":
			if v == "" {
				continue
			}
			if !restorableWindowsServer(v) {
				state.OtherProxy = "WinINET 包含非 HTTP(S)、认证或无法还原的代理格式"
				continue
			}
			state.WinServer = v
			proxies := parseWindowsProxyServer(v)
			state.HTTP, state.HTTPS = proxies["http"], proxies["https"]
			if !enabled {
				state.HTTP.Enabled, state.HTTPS.Enabled = false, false
			}
		}
	}
	if enabled && state.WinServer == "" && state.OtherProxy == "" {
		return ServiceState{}, fmt.Errorf("WinINET ProxyServer: %w", ErrDetectFailed)
	}
	return state, nil
}

func restorableWindowsServer(raw string) bool {
	if strings.ContainsAny(raw, "@/?#\\\r\n") {
		return false
	}
	seen := map[string]bool{}
	for _, segment := range strings.Split(raw, ";") {
		key, endpoint, keyed := strings.Cut(segment, "=")
		if !keyed {
			if strings.Contains(raw, ";") {
				return false
			}
			endpoint = segment
		} else {
			key = strings.ToLower(strings.TrimSpace(key))
			if (key != "http" && key != "https") || seen[key] {
				return false
			}
			seen[key] = true
		}
		proxy, ok := parseWindowsEndpoint(endpoint)
		if !ok || proxy.Authentication || validateHost(proxy.Host) != nil {
			return false
		}
	}
	return true
}

func parseWindowsOverrides(raw string) []string {
	overrides := []string{}
	for _, item := range strings.Split(raw, ";") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			overrides = append(overrides, trimmed)
		}
	}
	return overrides
}

// parseWindowsProxyServer understands both the single-endpoint form
// ("host:port") and the per-protocol form ("http=host:port;https=host:port").
// Credentials embedded in a value are recorded as authentication with a
// username only; the password is discarded and never captured.
func parseWindowsProxyServer(raw string) map[string]ProxyState {
	proxies := map[string]ProxyState{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return proxies
	}
	if !strings.Contains(trimmed, "=") {
		state, ok := parseWindowsEndpoint(trimmed)
		if ok {
			proxies["http"] = state
			proxies["https"] = state
		}
		return proxies
	}
	for _, segment := range strings.Split(trimmed, ";") {
		key, value, found := strings.Cut(segment, "=")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "http" && key != "https" {
			continue
		}
		if state, ok := parseWindowsEndpoint(value); ok {
			proxies[key] = state
		}
	}
	return proxies
}

func parseWindowsEndpoint(raw string) (ProxyState, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ProxyState{}, false
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Hostname() == "" {
		return ProxyState{}, false
	}
	portText := parsed.Port()
	if portText == "" {
		return ProxyState{}, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return ProxyState{}, false
	}
	state := ProxyState{Enabled: true, Host: parsed.Hostname(), Port: port}
	if parsed.User != nil {
		state.Authentication = true
		state.Username = parsed.User.Username()
	}
	return state, true
}

func addWindowsProxySteps(changes *plan, current ServiceState, enabled bool, server string) {
	active := current.HTTP.Enabled || current.HTTPS.Enabled
	setEnabled := func(value string) {
		changes.addCommand(windowsServiceName, ActionRegistrySet, windowsRegCommand,
			[]string{"add", windowsInternetSettingsKey, "/v", "ProxyEnable", "/t", "REG_DWORD", "/d", value, "/f"}, nil)
	}
	// Never activate a dormant endpoint while switching to or from AIH.
	if active && !enabled {
		setEnabled("0")
	}
	if current.WinServer != server {
		changes.addCommand(windowsServiceName, ActionRegistrySet, windowsRegCommand,
			[]string{"add", windowsInternetSettingsKey, "/v", "ProxyServer", "/t", "REG_SZ", "/d", server, "/f"}, nil)
	}
	if !active && enabled {
		setEnabled("1")
	}
}

// A failed reg.exe may have written its value. Project only commands from
// our apply plan, keeping a replacement endpoint dormant until ProxyEnable.
func (windowsBackend) projectApply(expected *ServiceState, owned ServiceState, action Action) bool {
	if action.Kind == ActionNotifySettingsChanged {
		return true
	}
	a := action.Args
	if action.Kind != ActionRegistrySet || action.Command != windowsRegCommand || len(a) != 9 ||
		a[0] != "add" || a[1] != windowsInternetSettingsKey || a[2] != "/v" || a[4] != "/t" || a[6] != "/d" || a[8] != "/f" {
		return false
	}
	switch {
	case a[3] == "ProxyServer" && a[5] == "REG_SZ" && a[7] == owned.WinServer:
		active := expected.HTTP.Enabled || expected.HTTPS.Enabled
		expected.WinServer, expected.HTTP, expected.HTTPS = owned.WinServer, owned.HTTP, owned.HTTPS
		expected.HTTP.Enabled, expected.HTTPS.Enabled = active, active
	case a[3] == "ProxyEnable" && a[5] == "REG_DWORD" && a[7] == "1":
		expected.HTTP, expected.HTTPS = owned.HTTP, owned.HTTPS
	case a[3] == "ProxyOverride" && a[5] == "REG_SZ" && a[7] == strings.Join(owned.Bypass, ";"):
		expected.Bypass = owned.Bypass
	default:
		return false
	}
	return true
}

func addWindowsBypassSteps(changes *plan, current []string, desired []string) {
	if desired == nil || equalStrings(current, desired) {
		return
	}
	changes.addCommand(windowsServiceName, ActionRegistrySet, windowsRegCommand,
		[]string{
			"add", windowsInternetSettingsKey,
			"/v", "ProxyOverride", "/t", "REG_SZ",
			"/d", strings.Join(desired, ";"), "/f",
		}, nil)
}

func notifyWindowsInternetSettings() error {
	for _, option := range []uintptr{internetOptionSettingsChanged, internetOptionRefresh} {
		result, _, callErr := internetSetOptionW.Call(0, option, 0, 0)
		if result != 0 {
			continue
		}
		if callErr != nil && callErr != syscall.Errno(0) {
			return callErr
		}
		return fmt.Errorf("InternetSetOptionW option %d failed", option)
	}
	return nil
}

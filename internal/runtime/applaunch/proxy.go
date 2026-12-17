package applaunch

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
)

// ProxyMode 描述一个应用接受代理的方式。
//
// 不是所有应用都能被代理：Chromium 系浏览器必须用 --proxy-server；其它应用
// 只能继承 HTTP(S)_PROXY 环境变量，是否生效取决于应用自身。把这个事实显式
// 暴露给 CLI / WebUI，避免把「启动成功」说成「代理生效」。
type ProxyMode string

const (
	// ProxyModeChromium 通过浏览器启动参数挂代理（可靠）。
	ProxyModeChromium ProxyMode = "chromium"
	// ProxyModeEnvironment 通过进程环境变量挂代理（尽力，应用可能忽略）。
	ProxyModeEnvironment ProxyMode = "environment"
	// Windows package activation cannot carry per-process proxy variables.
	ProxyModeSystem ProxyMode = "system"
)

// Label 返回给用户看的中文能力说明。
func (mode ProxyMode) Label() string {
	switch mode {
	case ProxyModeChromium:
		return "浏览器参数"
	case ProxyModeSystem:
		return "Windows 系统网络"
	case ProxyModeEnvironment:
		return "环境变量（尽力）"
	default:
		return string(mode)
	}
}

// Activation identifies a Windows package activation or directly spawned process.
type Activation struct {
	PID          int
	Adopted      bool
	StartedMicro int64
	Image        string
}

var ErrSystemNetwork = errors.New("此应用由 Windows 管理联网，不能指定单应用代理。请选择系统网络")

// ProxyOptions 描述一次带代理的启动。
type ProxyOptions struct {
	Activation *Activation
	// URL 是代理入口，例如 http://127.0.0.1:6152。
	URL string
	// AIHomeDir 决定 Chromium 独立 profile 的存放位置。
	AIHomeDir string
	// ProfileDir 可覆盖独立 profile 目录；为空时按应用名与端口派生。
	ProfileDir string
	// ExtraArgs 仅对 Chromium 系生效，追加在代理参数之后。
	ExtraArgs []string
	// Independent 强制启动独立实例（即使没有代理）。看台需要可追踪的进程，
	// 复用已有实例会拿到一个启动前就存在的 PID。
	Independent bool
	// Sandbox requests the macOS sandbox-exec launcher (Chromium/Electron).
	Sandbox bool
	// HoldFor, when set on Windows and the target is started directly (not via
	// Shell), starts the process suspended, calls HoldFor with its PID, and
	// only then resumes it. This lets a strict guard attach before the app's
	// first instruction instead of racing a post-launch PID scan.
	HoldFor func(pid int) error
}

// ProxyModeFor 判定应用的代理能力。
func ProxyModeFor(app launcher.App) ProxyMode {
	path := strings.ToLower(strings.TrimSpace(app.Path))
	if strings.HasPrefix(path, `shell:appsfolder\`) && strings.Contains(path, "!") {
		return ProxyModeSystem
	}
	haystack := strings.ToLower(strings.Join([]string{
		app.Name,
		app.Path,
		strings.Join(app.Aliases, " "),
	}, " "))
	for _, marker := range []string{
		"google chrome",
		"microsoft edge",
		"msedge",
		"brave browser",
		"chromium",
		"vivaldi",
		"opera",
	} {
		if strings.Contains(haystack, marker) {
			return ProxyModeChromium
		}
	}
	if strings.HasPrefix(path, `shell:appsfolder\`) || strings.HasSuffix(path, ".lnk") {
		return ProxyModeSystem
	}
	return ProxyModeEnvironment
}

// NeedsWindowsShell reports whether Windows must hand off to the Shell.
// Unlike a suspended child, the Shell cannot be held for pre-launch isolation.
func NeedsWindowsShell(app launcher.App) bool {
	path := strings.ToLower(strings.TrimSpace(app.Path))
	return (strings.HasPrefix(path, `shell:appsfolder\`) || strings.HasSuffix(path, ".lnk")) && ProxyModeFor(app) != ProxyModeChromium
}

// StrictUnavailable reports static launch constraints only. The concrete
// guard and permissions must still be checked immediately before activation.
func StrictUnavailable(app launcher.App) string {
	if runtime.GOOS == "darwin" && (ProxyModeFor(app) != ProxyModeChromium || !strings.HasSuffix(strings.TrimSpace(app.Path), ".app")) {
		return "macOS 严格隔离仅支持可独立启动的 Chromium 应用包"
	}
	if runtime.GOOS == "windows" && NeedsWindowsShell(app) {
		return "Windows Shell 无法在启动前挂载严格隔离"
	}
	return ""
}

// OpenWithProxy 启动一个独立实例并注入本次进程的代理。
//
// URL 为空时退化为普通启动，返回应用自身的代理能力供调用方展示。
func OpenWithProxy(ctx context.Context, app launcher.App, options ProxyOptions) (ProxyMode, error) {
	mode := ProxyModeFor(app)
	proxyURL := strings.TrimSpace(options.URL)
	if mode == ProxyModeSystem && proxyURL != "" {
		return mode, ErrSystemNetwork
	}
	if proxyURL == "" && !options.Independent {
		return mode, New().Open(ctx, app)
	}
	if mode == ProxyModeChromium && proxyURL != "" && strings.TrimSpace(options.ProfileDir) == "" {
		options.ProfileDir = defaultChromiumProfile(app, proxyURL, options.AIHomeDir)
	}
	return mode, openWithProxy(ctx, app, mode, proxyURL, options)
}

// ProfileDir returns the isolated browser profile used by a proxied launch.
// Non-Chromium apps and empty proxy URLs return "".
func ProfileDir(app launcher.App, proxyURL, aiHomeDir string) string {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" || ProxyModeFor(app) != ProxyModeChromium {
		return ""
	}
	return defaultChromiumProfile(app, proxyURL, aiHomeDir)
}

// OpenWithProxy 与包级函数同义，供依赖注入的 Launcher 端口使用。
func (l *Launcher) OpenWithProxy(ctx context.Context, app launcher.App, options ProxyOptions) (ProxyMode, error) {
	return OpenWithProxy(ctx, app, options)
}

// ProxyEnvironment 返回本次启动注入的代理环境变量；大小写两套都写入，
// 因为不同工具链读取不同的变量名。
func ProxyEnvironment(proxyURL string) map[string]string {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return nil
	}
	bypass := "127.0.0.1,localhost,::1"
	return map[string]string{
		"HTTP_PROXY":  proxyURL,
		"HTTPS_PROXY": proxyURL,
		"ALL_PROXY":   proxyURL,
		"NO_PROXY":    bypass,
		"http_proxy":  proxyURL,
		"https_proxy": proxyURL,
		"all_proxy":   proxyURL,
		"no_proxy":    bypass,
	}
}

// DefaultProxyURL prefers the authenticated control channel. Never route an
// app into an unrelated process just because it happens to listen on 6152.
func DefaultProxyURL(aiHomeDir string) string {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(userHome, ".ai_home")
	}
	if client, err := proxycontrol.Load(home); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		status, err := client.Status(ctx)
		if err == nil && status.Running && proxyURLReachable(status.HTTPURL) {
			return status.HTTPURL
		}
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, "run", "proxy", "entry.json"))
	if err == nil {
		var entry struct {
			HTTPURL string `json:"httpUrl"`
		}
		if json.Unmarshal(raw, &entry) == nil && proxyURLReachable(entry.HTTPURL) {
			return strings.TrimSpace(entry.HTTPURL)
		}
	}
	// ValidateResolved rejects missing local proxies before launch or restart.
	return ""
}

func proxyURLReachable(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Port() == "" || !net.ParseIP(parsed.Hostname()).IsLoopback() {
		return false
	}
	connection, err := net.DialTimeout("tcp", parsed.Host, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func defaultChromiumProfile(app launcher.App, proxyURL, aiHomeDir string) string {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(userHome, ".ai_home")
	}
	port := "proxy"
	if index := strings.LastIndex(proxyURL, ":"); index >= 0 {
		port = strings.Trim(proxyURL[index+1:], "/")
	}
	slug := slugForApp(app)
	return filepath.Join(home, "run", "app-proxy", slug+"-"+port)
}

func slugForApp(app launcher.App) string {
	candidate := strings.TrimSpace(app.Name)
	if candidate == "" {
		candidate = filepath.Base(strings.TrimSpace(app.Path))
	}
	var builder strings.Builder
	for _, runeValue := range strings.ToLower(candidate) {
		switch {
		case unicode.IsLetter(runeValue), unicode.IsDigit(runeValue):
			builder.WriteRune(runeValue)
		case runeValue == '-', runeValue == '_':
			builder.WriteRune(runeValue)
		default:
			builder.WriteByte('-')
		}
	}
	slug := strings.Trim(builder.String(), "-")
	if slug == "" {
		return "app"
	}
	return slug
}

// chromiumArguments 是 Chromium 系浏览器的代理参数；独立 profile 是必需的，
// 否则已有实例会接管启动并把参数丢掉。
func chromiumArguments(proxyURL, profileDir string, extra []string) []string {
	args := []string{
		"--proxy-server=" + proxyURL,
		"--proxy-bypass-list=127.0.0.1;localhost;::1",
	}
	if profileDir != "" {
		args = append(args, "--user-data-dir="+profileDir)
	}
	return append(args, extra...)
}

func ensureProfileDir(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return os.MkdirAll(path, 0o700)
}

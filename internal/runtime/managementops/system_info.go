package managementops

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// ServerSystemInfo 描述 Server 宿主机与进程运行态摘要，供 CLI 与 WebUI 展示图标、版本与硬件信息。
type ServerSystemInfo struct {
	OS                 string `json:"os"`
	OSFamily           string `json:"osFamily"`
	OSName             string `json:"osName"`
	OSVersion          string `json:"osVersion,omitempty"`
	Arch               string `json:"arch"`
	Hostname           string `json:"hostname,omitempty"`
	CPUCount           int    `json:"cpuCount"`
	MemoryTotalBytes   uint64 `json:"memoryTotalBytes,omitempty"`
	MemoryProcessBytes uint64 `json:"memoryProcessBytes,omitempty"`
	Goroutines         int    `json:"goroutines"`
	GoVersion          string `json:"goVersion"`
	AIHVersion         string `json:"aihVersion,omitempty"`
	GitCommit          string `json:"gitCommit,omitempty"`
	PID                int    `json:"pid"`
	StartedAtMs        int64  `json:"startedAtMs,omitempty"`
	AIHomeDir          string `json:"aiHomeDir,omitempty"`
}

// ServerConfigSummary 是不包含任何明文密钥的 Server 运行配置公开摘要。
type ServerConfigSummary struct {
	Host                    string `json:"host"`
	Port                    int    `json:"port"`
	OpenNetwork             bool   `json:"openNetwork"`
	GoCoreEnabled           bool   `json:"goCoreEnabled"`
	ProxyConfigured         bool   `json:"proxyConfigured"`
	ProxyURLMasked          string `json:"proxyUrlMasked,omitempty"`
	NoProxy                 string `json:"noProxy,omitempty"`
	ModelCacheSync          string `json:"modelCacheSync,omitempty"`
	ModelsProbeAccounts     int    `json:"modelsProbeAccounts,omitempty"`
	WindowActivation        bool   `json:"windowActivation"`
	MCPBridgeSharing        string `json:"mcpBridgeSharing,omitempty"`
	RelayPortMode           string `json:"relayPortMode,omitempty"`
	MaxAttempts             int    `json:"maxAttempts,omitempty"`
	LargePasteChars         int    `json:"largePasteChars,omitempty"`
	Upstream429RetryEnabled bool   `json:"upstream429RetryEnabled"`
	Upstream429BackoffCount int    `json:"upstream429BackoffCount,omitempty"`
	ConcurrencySummary      string `json:"concurrencySummary,omitempty"`
	APIKeyConfigured        bool   `json:"apiKeyConfigured"`
	ManagementKeyConfigured bool   `json:"managementKeyConfigured"`
}

type staticHostFacts struct {
	osFamily         string
	osName           string
	osVersion        string
	hostname         string
	memoryTotalBytes uint64
	aihVersion       string
	gitCommit        string
}

var (
	staticHostOnce sync.Once
	staticHost     staticHostFacts
)

func getStaticHostFacts() staticHostFacts {
	staticHostOnce.Do(func() {
		family, name, version, memBytes := detectPlatformFacts()
		if family == "" {
			family = runtime.GOOS
		}
		if name == "" {
			name = runtime.GOOS
		}
		hostname, _ := os.Hostname()
		aihVer := resolvePackageAIHVersion()
		gitCommit := resolveBuildGitCommit()
		staticHost = staticHostFacts{
			osFamily:         family,
			osName:           name,
			osVersion:        version,
			hostname:         strings.TrimSpace(hostname),
			memoryTotalBytes: memBytes,
			aihVersion:       aihVer,
			gitCommit:        gitCommit,
		}
	})
	return staticHost
}

// CollectLocalSystemInfo 采集当前宿主与 Go 进程的系统信息，不执行阻塞 I/O。
func CollectLocalSystemInfo(aiHomeDir string, startedAt time.Time) *ServerSystemInfo {
	facts := getStaticHostFacts()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	startedMs := int64(0)
	if !startedAt.IsZero() {
		startedMs = startedAt.UnixMilli()
	}
	return &ServerSystemInfo{
		OS:                 runtime.GOOS,
		OSFamily:           facts.osFamily,
		OSName:             facts.osName,
		OSVersion:          facts.osVersion,
		Arch:               runtime.GOARCH,
		Hostname:           facts.hostname,
		CPUCount:           runtime.NumCPU(),
		MemoryTotalBytes:   facts.memoryTotalBytes,
		MemoryProcessBytes: mem.Alloc,
		Goroutines:         runtime.NumGoroutine(),
		GoVersion:          runtime.Version(),
		AIHVersion:         facts.aihVersion,
		GitCommit:          facts.gitCommit,
		PID:                os.Getpid(),
		StartedAtMs:        startedMs,
		AIHomeDir:          strings.TrimSpace(aiHomeDir),
	}
}

// CollectLocalConfigSummary 从 config:server 汇总安全的非涉密运行配置快照。
func CollectLocalConfigSummary(ctx context.Context, aiHomeDir, fallbackHost string, fallbackPort int, apiKeyConfiguredFallback bool) *ServerConfigSummary {
	host := strings.TrimSpace(fallbackHost)
	if host == "" {
		host = serverconfig.DefaultHost
	}
	port := fallbackPort
	if port <= 0 || port > 65535 {
		port = serverconfig.DefaultPort
	}
	summary := &ServerConfigSummary{
		Host:                    host,
		Port:                    port,
		GoCoreEnabled:           true,
		ModelCacheSync:          "background",
		ModelsProbeAccounts:     2,
		MCPBridgeSharing:        "global",
		RelayPortMode:           "auto",
		APIKeyConfigured:        apiKeyConfiguredFallback,
		ManagementKeyConfigured: false,
	}

	root := strings.TrimSpace(aiHomeDir)
	if root == "" {
		return summary
	}
	store, err := appstate.OpenServerConfigStore(root)
	if err != nil {
		return summary
	}
	raw, found, err := store.ReadServerConfig(ctx)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return summary
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil || cfg == nil {
		return summary
	}

	if v := sysStrVal(cfg["host"]); v != "" {
		summary.Host = v
	}
	if p := sysIntVal(cfg["port"]); p > 0 && p <= 65535 {
		summary.Port = p
	}
	summary.OpenNetwork = sysBoolVal(cfg["openNetwork"], summary.OpenNetwork)
	summary.GoCoreEnabled = sysBoolVal(cfg["goCoreEnabled"], summary.GoCoreEnabled)
	summary.WindowActivation = sysBoolVal(cfg["windowActivation"], summary.WindowActivation)

	if proxyRaw := sysStrVal(cfg["proxyUrl"]); proxyRaw != "" {
		summary.ProxyConfigured = true
		summary.ProxyURLMasked = maskProxyURL(proxyRaw)
	}
	if np := sysStrVal(cfg["noProxy"]); np != "" {
		summary.NoProxy = np
	}
	if v := sysStrVal(cfg["modelCacheSync"]); v != "" {
		summary.ModelCacheSync = v
	}
	if n := sysIntVal(cfg["modelsProbeAccounts"]); n > 0 {
		summary.ModelsProbeAccounts = n
	}
	if v := sysStrVal(cfg["mcpBridgeSharing"]); v != "" {
		summary.MCPBridgeSharing = v
	}
	if v := sysStrVal(cfg["relayPortMode"]); v != "" {
		summary.RelayPortMode = v
	}
	if n := sysIntVal(cfg["maxAttempts"]); n > 0 {
		summary.MaxAttempts = n
	}
	if n := sysIntVal(cfg["largePasteChars"]); n > 0 {
		summary.LargePasteChars = n
	}
	if sysStrVal(cfg["apiKey"]) != "" {
		summary.APIKeyConfigured = true
	}
	if sysStrVal(cfg["managementKey"]) != "" {
		summary.ManagementKeyConfigured = true
	}
	if retryObj, ok := cfg["upstream429Retry"].(map[string]any); ok {
		summary.Upstream429RetryEnabled = sysBoolVal(retryObj["enabled"], false)
		if backoffs, ok := retryObj["backoffSeconds"].([]any); ok {
			summary.Upstream429BackoffCount = len(backoffs)
		}
	}
	if concObj, ok := cfg["concurrency"].(map[string]any); ok {
		summary.ConcurrencySummary = formatConcurrencySummary(concObj)
	}
	return summary
}

func maskProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "已配置"
	}
	if u.User != nil {
		return u.Scheme + "://***@" + u.Host
	}
	return u.Scheme + "://" + u.Host
}

func formatConcurrencySummary(conc map[string]any) string {
	parts := []string{}
	if g, ok := conc["global"].(map[string]any); ok {
		if mc := sysIntVal(g["maxConcurrency"]); mc > 0 {
			parts = append(parts, "全局并发 "+sysItoa(mc))
		}
	}
	if mc := sysIntVal(conc["maxConcurrency"]); mc > 0 && len(parts) == 0 {
		parts = append(parts, "全局并发 "+sysItoa(mc))
	}
	if provs, ok := conc["providers"].(map[string]any); ok && len(provs) > 0 {
		parts = append(parts, sysItoa(len(provs))+" 个厂商规则")
	}
	if accts, ok := conc["accounts"].(map[string]any); ok && len(accts) > 0 {
		parts = append(parts, sysItoa(len(accts))+" 个账号规则")
	}
	return strings.Join(parts, " · ")
}

func sysItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func sysStrVal(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func sysIntVal(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	}
	return 0
}

func sysBoolVal(v any, fallback bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return fallback
}

func resolvePackageAIHVersion() string {
	if envVer := strings.TrimSpace(os.Getenv("AIH_VERSION")); envVer != "" {
		return envVer
	}
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		candidates = append(candidates, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, wd)
	}
	for _, start := range candidates {
		dir := start
		for range 5 {
			f, err := os.Open(filepath.Join(dir, "package.json"))
			if err == nil {
				var pkg struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				}
				decErr := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&pkg)
				_ = f.Close()
				if decErr == nil && (pkg.Name == "proxy.meadeo.com" || pkg.Name == "ai-home") && strings.TrimSpace(pkg.Version) != "" {
					return strings.TrimSpace(pkg.Version)
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

func resolveBuildGitCommit() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" {
			rev := strings.TrimSpace(s.Value)
			if len(rev) > 9 {
				rev = rev[:9]
			}
			return rev
		}
	}
	return ""
}

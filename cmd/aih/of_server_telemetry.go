package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/managementops"
)

// of_server_telemetry.go：Server 节点实时探测与平台视觉元数据层。
// 统一复用 /v0/management/status（含 system 与 config 公开摘要）及本机 managementops 采集器，
// 为 CLI Server 工作台提供操作系统图标、AIH 版本、硬件规格、延迟 RTT 与完整非涉密配置。

type ofServerTelemetry struct {
	Probing          bool
	Probed           bool
	Online           bool
	RTTMs            int64
	ErrText          string
	Backend          string
	ProviderMode     string
	Strategy         string
	TotalAccounts    int
	ActiveAccounts   int
	CooldownAccounts int
	ModelsCached     int
	TotalRequests    uint64
	SuccessRate      float64
	TimeoutRate      float64
	UptimeSec        int64
	Providers        map[string]managementops.ProviderStatus
	System           *managementops.ServerSystemInfo
	Config           *managementops.ServerConfigSummary
}

type ofOSBrand struct {
	Icon  string
	Label string
	Color [3]int
}

func ofOSBrandMeta(osFamily, osRaw string) ofOSBrand {
	f := strings.ToLower(strings.TrimSpace(osFamily))
	if f == "" {
		f = strings.ToLower(strings.TrimSpace(osRaw))
	}
	switch {
	case strings.Contains(f, "mac") || f == "darwin":
		return ofOSBrand{Icon: "⌘", Label: "macOS", Color: ofDeep}
	case strings.Contains(f, "ubuntu"):
		return ofOSBrand{Icon: "◎", Label: "Ubuntu", Color: ofWarn}
	case strings.Contains(f, "debian"):
		return ofOSBrand{Icon: "◉", Label: "Debian", Color: ofBad}
	case strings.Contains(f, "win"):
		return ofOSBrand{Icon: "❖", Label: "Windows", Color: [3]int{56, 189, 248}}
	case strings.Contains(f, "fedora") || strings.Contains(f, "rhel") || strings.Contains(f, "centos"):
		return ofOSBrand{Icon: "◈", Label: "Linux", Color: [3]int{56, 189, 248}}
	case strings.Contains(f, "arch"):
		return ofOSBrand{Icon: "△", Label: "Arch", Color: ofGood}
	case strings.Contains(f, "alpine"):
		return ofOSBrand{Icon: "▲", Label: "Alpine", Color: ofPink}
	case strings.Contains(f, "linux"):
		return ofOSBrand{Icon: "◈", Label: "Linux", Color: ofGood}
	default:
		return ofOSBrand{Icon: "⬡", Label: "Server", Color: ofDim}
	}
}

func ofFormatBytesCompact(b uint64) string {
	if b == 0 {
		return "—"
	}
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
		tb = gb * 1024
	)
	v := float64(b)
	switch {
	case v >= tb:
		return fmt.Sprintf("%.1f TB", v/tb)
	case v >= gb:
		return fmt.Sprintf("%.1f GB", v/gb)
	case v >= mb:
		return fmt.Sprintf("%.1f MB", v/mb)
	case v >= kb:
		return fmt.Sprintf("%.0f KB", v/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func ofFormatUptimeCompact(sec int64) string {
	if sec <= 0 {
		return "—"
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %02dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %02dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm %02ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func ofServerProbeKey(entry serverBrowserEntry) string {
	if entry.local {
		return "local"
	}
	return entry.id
}

func ofBuildTelemetryFromCachedInfo(cached map[string]any) *ofServerTelemetry {
	if len(cached) == 0 {
		return nil
	}
	str := func(k string) string {
		if v, ok := cached[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	num := func(k string) int64 {
		switch t := cached[k].(type) {
		case float64:
			return int64(t)
		case int64:
			return t
		case int:
			return int64(t)
		}
		return 0
	}
	bl := func(k string) bool {
		b, _ := cached[k].(bool)
		return b
	}
	sys := &managementops.ServerSystemInfo{
		OS:                 str("os"),
		OSFamily:           str("osFamily"),
		OSName:             str("osName"),
		OSVersion:          str("osVersion"),
		Arch:               str("arch"),
		Hostname:           str("hostname"),
		CPUCount:           int(num("cpuCount")),
		MemoryTotalBytes:   uint64(maxInt64(0, num("memoryTotalBytes"))),
		MemoryProcessBytes: uint64(maxInt64(0, num("memoryProcessBytes"))),
		Goroutines:         int(num("goroutines")),
		GoVersion:          str("goVersion"),
		AIHVersion:         str("aihVersion"),
		GitCommit:          str("gitCommit"),
		PID:                int(num("pid")),
		AIHomeDir:          str("aiHomeDir"),
	}
	if sys.OS == "" && sys.OSName == "" && sys.AIHVersion == "" {
		sys = nil
	}
	cfg := &managementops.ServerConfigSummary{
		Port:                    int(num("port")),
		OpenNetwork:             bl("openNetwork"),
		GoCoreEnabled:           bl("goCoreEnabled"),
		ProxyConfigured:         bl("proxyConfigured"),
		ProxyURLMasked:          str("proxyUrlMasked"),
		ModelCacheSync:          str("modelCacheSync"),
		ModelsProbeAccounts:     int(num("modelsProbeAccounts")),
		WindowActivation:        bl("windowActivation"),
		MCPBridgeSharing:        str("mcpBridgeSharing"),
		RelayPortMode:           str("relayPortMode"),
		MaxAttempts:             int(num("maxAttempts")),
		LargePasteChars:         int(num("largePasteChars")),
		Upstream429RetryEnabled: bl("upstream429RetryEnabled"),
		ConcurrencySummary:      str("concurrencySummary"),
		APIKeyConfigured:        bl("apiKeyConfigured"),
		ManagementKeyConfigured: bl("managementKeyConfigured"),
	}
	if cfg.Port == 0 && cfg.ModelCacheSync == "" && !cfg.ProxyConfigured {
		cfg = nil
	}
	return &ofServerTelemetry{
		Backend:      str("backend"),
		Strategy:     str("strategy"),
		ProviderMode: str("providerMode"),
		ModelsCached: int(num("modelsCached")),
		UptimeSec:    num("uptimeSec"),
		System:       sys,
		Config:       cfg,
	}
}

// ofProbeServerNode 并发安全地探测单个本机或远端 Server 的实时系统信息、运行态指标与公开配置。
func ofProbeServerNode(ctx context.Context, home string, entry serverBrowserEntry) *ofServerTelemetry {
	if entry.local {
		return ofProbeLocalServerNode(ctx, home)
	}
	return ofProbeRemoteServerNode(ctx, entry)
}

func ofProbeLocalServerNode(ctx context.Context, home string) *ofServerTelemetry {
	localSys := managementops.CollectLocalSystemInfo(home, time.Time{})
	localCfg := managementops.CollectLocalConfigSummary(ctx, home, "", 0, false)
	out := &ofServerTelemetry{
		Probed: true,
		System: localSys,
		Config: localCfg,
	}

	port := localCfg.Port
	if port <= 0 {
		port = managementops.DefaultServerPort
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	key := resolveManagementKey(home)

	probeCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	status, rttMs, err := ofFetchServerStatusJSON(probeCtx, endpoint, key)
	if err != nil {
		out.Online = false
		out.ErrText = "本机服务未运行（本地直读）"
		return out
	}
	ofApplyStatusToTelemetry(out, status, rttMs)
	if out.System == nil {
		out.System = localSys
	}
	if out.Config == nil {
		out.Config = localCfg
	}
	return out
}

func ofProbeRemoteServerNode(ctx context.Context, entry serverBrowserEntry) *ofServerTelemetry {
	out := &ofServerTelemetry{Probed: true}
	if cached := ofBuildTelemetryFromCachedInfo(entry.cachedInfo); cached != nil {
		*out = *cached
		out.Probed = true
	}
	endpoint := strings.TrimRight(strings.TrimSpace(entry.endpoint), "/")
	if endpoint == "" {
		out.ErrText = "缺少 Server Endpoint"
		return out
	}
	if strings.TrimSpace(entry.managementKey) == "" {
		out.ErrText = "未配置 Management Key（无法拉取实时状态）"
		return out
	}

	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	status, rttMs, err := ofFetchServerStatusJSON(probeCtx, endpoint, entry.managementKey)
	if err != nil {
		out.Online = false
		out.ErrText = err.Error()
		return out
	}
	ofApplyStatusToTelemetry(out, status, rttMs)

	// 兼容尚未升级的旧版远端 Server：若 /v0/management/status 未附带 config，补充读取公开配置接口。
	if out.Config == nil {
		if cfg, cfgErr := ofFetchRemoteServerConfigSummary(probeCtx, endpoint, entry.managementKey); cfgErr == nil && cfg != nil {
			out.Config = cfg
		}
	}
	return out
}

func ofApplyStatusToTelemetry(out *ofServerTelemetry, status managementops.StatusResponse, rttMs int64) {
	out.Online = true
	out.RTTMs = rttMs
	out.ErrText = ""
	out.Backend = status.Backend
	out.ProviderMode = status.ProviderMode
	out.Strategy = status.Strategy
	out.TotalAccounts = status.TotalAccounts
	out.ActiveAccounts = status.ActiveAccounts
	out.CooldownAccounts = status.CooldownAccounts
	out.ModelsCached = status.ModelsCached
	out.TotalRequests = status.TotalRequests
	out.SuccessRate = status.SuccessRate
	out.TimeoutRate = status.TimeoutRate
	out.UptimeSec = status.UptimeSec
	out.Providers = status.Providers
	if status.System != nil {
		out.System = status.System
	}
	if status.Config != nil {
		out.Config = status.Config
	}
}

func ofFetchServerStatusJSON(ctx context.Context, endpoint, managementKey string) (managementops.StatusResponse, int64, error) {
	var zero managementops.StatusResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/v0/management/status", nil)
	if err != nil {
		return zero, 0, fmt.Errorf("无效地址")
	}
	if strings.TrimSpace(managementKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(managementKey))
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 2500 * time.Millisecond}
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return zero, 0, fmt.Errorf("连接超时")
		}
		return zero, 0, fmt.Errorf("无法连接")
	}
	defer func() { _ = resp.Body.Close() }()
	rtt := maxInt64(1, time.Since(started).Milliseconds())
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return zero, rtt, fmt.Errorf("管理认证失败 (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return zero, rtt, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var parsed managementops.StatusResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed); err != nil {
		return zero, rtt, fmt.Errorf("响应解析失败")
	}
	return parsed, rtt, nil
}

func ofFetchRemoteServerConfigSummary(ctx context.Context, endpoint, managementKey string) (*managementops.ServerConfigSummary, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/v1/management/webui/server-config", nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(managementKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(managementKey))
	}
	client := &http.Client{Timeout: 2000 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	var payload struct {
		OK     bool `json:"ok"`
		Config struct {
			Host                string  `json:"host"`
			Port                int     `json:"port"`
			OpenNetwork         bool    `json:"openNetwork"`
			ProxyURL            string  `json:"proxyUrl"`
			NoProxy             string  `json:"noProxy"`
			ModelsProbeAccounts float64 `json:"modelsProbeAccounts"`
			ModelCacheSync      string  `json:"modelCacheSync"`
			WindowActivation    bool    `json:"windowActivation"`
			GoCoreEnabled       bool    `json:"goCoreEnabled"`
			MCPBridgeSharing    string  `json:"mcpBridgeSharing"`
			RelayPortMode       string  `json:"relayPortMode"`
			MaxAttempts         float64 `json:"maxAttempts"`
			LargePasteChars     int     `json:"largePasteChars"`
			Upstream429Retry    struct {
				Enabled        bool  `json:"enabled"`
				BackoffSeconds []int `json:"backoffSeconds"`
			} `json:"upstream429Retry"`
			APIKeyConfigured        bool `json:"apiKeyConfigured"`
			ManagementKeyConfigured bool `json:"managementKeyConfigured"`
		} `json:"config"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	c := payload.Config
	return &managementops.ServerConfigSummary{
		Host:                    c.Host,
		Port:                    c.Port,
		OpenNetwork:             c.OpenNetwork,
		GoCoreEnabled:           c.GoCoreEnabled,
		ProxyConfigured:         strings.TrimSpace(c.ProxyURL) != "",
		ProxyURLMasked:          strings.TrimSpace(c.ProxyURL),
		NoProxy:                 c.NoProxy,
		ModelCacheSync:          c.ModelCacheSync,
		ModelsProbeAccounts:     int(c.ModelsProbeAccounts),
		WindowActivation:        c.WindowActivation,
		MCPBridgeSharing:        c.MCPBridgeSharing,
		RelayPortMode:           c.RelayPortMode,
		MaxAttempts:             int(c.MaxAttempts),
		LargePasteChars:         c.LargePasteChars,
		Upstream429RetryEnabled: c.Upstream429Retry.Enabled,
		Upstream429BackoffCount: len(c.Upstream429Retry.BackoffSeconds),
		APIKeyConfigured:        c.APIKeyConfigured,
		ManagementKeyConfigured: c.ManagementKeyConfigured,
	}, nil
}

type ofProviderCountRow struct {
	ID     string
	Active int
	Total  int
}

func ofSortedProviderCounts(m map[string]managementops.ProviderStatus) []ofProviderCountRow {
	rows := make([]ofProviderCountRow, 0, len(m))
	for id, st := range m {
		if st.Total <= 0 {
			continue
		}
		rows = append(rows, ofProviderCountRow{ID: id, Active: st.Active, Total: st.Total})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Total != rows[j].Total {
			return rows[i].Total > rows[j].Total
		}
		return rows[i].ID < rows[j].ID
	})
	return rows
}

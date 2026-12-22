package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egresssource"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

const (
	stateFileVersion       = 1
	defaultProbeURL        = "https://www.gstatic.com/generate_204"
	controllerTimeout      = 5 * time.Second
	mihomoProbeGroup       = "AIH-PROBE"
	mihomoGlobalGroup      = "GLOBAL"
	defaultProbeTimeoutMS  = 5000
	defaultProbeIntervalMS = 60 * 1000
)

// PoolStateFile 对应 <aiHomeDir>/run/egress-pool/state.json。
type PoolStateFile struct {
	SourceRevision    string              `json:"sourceRevision,omitempty"`
	NodeIDs           map[string]string   `json:"nodeIds,omitempty"`
	EngineFingerprint string              `json:"engineFingerprint,omitempty"`
	Version           int                 `json:"version"`
	OwnerPID          int                 `json:"ownerPid"`
	CorePID           int                 `json:"corePid"`
	ProxyURL          string              `json:"proxyUrl"`
	ControllerPort    int                 `json:"controllerPort"`
	Secret            string              `json:"secret"`
	StartedAt         int64               `json:"startedAt"`
	CoreKind          string              `json:"coreKind,omitempty"`
	CoreVersion       string              `json:"coreVersion,omitempty"`
	GlobalGroup       string              `json:"globalGroup,omitempty"`
	Lanes             map[string]string   `json:"lanes"`
	SessionLanes      map[string][]string `json:"sessionLanes"`
	LaneOverflow      map[string]bool     `json:"laneOverflow,omitempty"`
}

// PoolConfigListener 描述 config.json 中的 listeners 条目。
type PoolConfigListener struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Port   int    `json:"port"`
	Listen string `json:"listen"`
	Proxy  string `json:"proxy"`
}

// PoolConfigProxy 描述 config.json 中单个出站节点的脱敏摘要。
type PoolConfigProxy struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Server   string `json:"server"`
	Port     int    `json:"port"`
	Protocol string `json:"-"`
}

// PoolRuntimeConfig 解析 <aiHomeDir>/run/egress-pool/config.json 得到的运行配置。
type PoolRuntimeConfig struct {
	MixedPort      int
	ControllerPort int
	Secret         string
	Proxies        []PoolConfigProxy
	ProbePort      int
	LanePorts      map[int]int
}

// ControllerProxyInfo 描述 mihomo GET /proxies 单项返回结构。
type ControllerProxyInfo struct {
	Name string   `json:"name"`
	Type string   `json:"type"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

// ReadPoolStateFile 读取并校验 <aiHomeDir>/run/egress-pool/state.json。
func ReadPoolStateFile(aiHomeDir string) (*PoolStateFile, error) {
	trimmed := strings.TrimSpace(aiHomeDir)
	if trimmed == "" {
		return nil, errors.New("egress_pool_server_not_running")
	}
	raw, err := os.ReadFile(filepath.Join(trimmed, "run", "egress-pool", "state.json"))
	if err != nil {
		return nil, errors.New("egress_pool_server_not_running")
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("egress_pool_server_not_running")
	}
	if int64Field(doc["version"]) != stateFileVersion {
		return nil, errors.New("egress_pool_server_not_running")
	}
	ownerPID := parsePIDAny(doc["ownerPid"])
	corePID := parsePIDAny(doc["corePid"])
	proxyURL := strings.TrimSpace(stringField(doc["proxyUrl"]))
	if ownerPID <= 0 || corePID <= 0 || !IsLoopbackHTTPURL(proxyURL) {
		return nil, errors.New("egress_pool_server_not_running")
	}
	lanes := make(map[string]string)
	if rawLanes, ok := doc["lanes"].(map[string]any); ok {
		for ref, val := range rawLanes {
			u := strings.TrimSpace(stringField(val))
			if _, valid := val.(string); valid && strings.TrimSpace(ref) != "" && (u == "" || IsLoopbackHTTPURL(u)) {
				lanes[ref] = u
			}
		}
	}
	sessionLanes := make(map[string][]string)
	if rawSess, ok := doc["sessionLanes"].(map[string]any); ok {
		for ref, val := range rawSess {
			items, ok := val.([]any)
			if !ok || strings.TrimSpace(ref) == "" {
				continue
			}
			var urls []string
			for _, item := range items {
				u := strings.TrimSpace(stringField(item))
				if IsLoopbackHTTPURL(u) {
					urls = append(urls, u)
				}
			}
			if len(urls) > 0 {
				sessionLanes[ref] = urls
			}
		}
	}
	nodeIDs := map[string]string{}
	if raw, ok := doc["nodeIds"].(map[string]any); ok {
		for tag, v := range raw {
			if id := stringField(v); id != "" && !IsRuntimeNodeName(id) {
				nodeIDs[tag] = id
			}
		}
	}
	return &PoolStateFile{
		SourceRevision: stringField(doc["sourceRevision"]),
		NodeIDs:        nodeIDs, EngineFingerprint: stringField(doc["engineFingerprint"]),
		Version:        stateFileVersion,
		OwnerPID:       ownerPID,
		CorePID:        corePID,
		ProxyURL:       proxyURL,
		ControllerPort: int(int64Field(doc["controllerPort"])),
		Secret:         stringField(doc["secret"]),
		StartedAt:      int64Field(doc["startedAt"]),
		CoreKind:       strings.TrimSpace(stringField(doc["coreKind"])),
		CoreVersion:    strings.TrimSpace(stringField(doc["coreVersion"])),
		GlobalGroup:    strings.TrimSpace(stringField(doc["globalGroup"])),
		Lanes:          lanes,
		SessionLanes:   sessionLanes,
		LaneOverflow:   egresssource.ReadLaneOverflow(doc, lanes),
	}, nil
}

// DefaultPIDAlive uses a process handle on Windows and signal 0 on Unix.
func DefaultPIDAlive(pid int) bool { return platform.ProcessAlive(pid) }

// ReadLivePoolState 仅在 owner 与 core 均存活时返回有效状态，否则给出明确原因。
func ReadLivePoolState(aiHomeDir string, pidAlive func(int) bool) (*PoolStateFile, string) {
	if pidAlive == nil {
		pidAlive = DefaultPIDAlive
	}
	state, err := ReadPoolStateFile(aiHomeDir)
	if err != nil || state == nil {
		return nil, "egress_pool_server_not_running"
	}
	if !pidAlive(state.OwnerPID) {
		return nil, "egress_pool_server_not_running"
	}
	if !pidAlive(state.CorePID) {
		return nil, "egress_pool_core_exited"
	}
	return state, ""
}

// ReadPoolRuntimeConfig 解析当前池配置（mihomo config.json 或 sing-box.json）。
func ReadPoolRuntimeConfig(aiHomeDir string) (*PoolRuntimeConfig, bool) {
	trimmed := strings.TrimSpace(aiHomeDir)
	if trimmed == "" {
		return nil, false
	}
	if state, err := ReadPoolStateFile(trimmed); err == nil && state != nil {
		return runtimeConfigForState(trimmed, state)
	}
	if cfg, ok := readMihomoPoolRuntimeConfig(trimmed); ok {
		return cfg, true
	}
	return readSingBoxPoolRuntimeConfig(trimmed)
}

func runtimeConfigForState(home string, state *PoolStateFile) (*PoolRuntimeConfig, bool) {
	var cfg *PoolRuntimeConfig
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(state.CoreKind)), "plugin:") {
	case "sing-box":
		cfg, _ = readSingBoxPoolRuntimeConfig(home)
	case "mihomo":
		cfg, _ = readMihomoPoolRuntimeConfig(home)
	default:
		// Legacy state and third-party engines may not identify their format.
		cfg, _ = readMihomoPoolRuntimeConfig(home)
		if cfg == nil || cfg.Secret != state.Secret || cfg.ControllerPort != state.ControllerPort {
			cfg, _ = readSingBoxPoolRuntimeConfig(home)
		}
	}
	if cfg == nil || state.Secret == "" || cfg.Secret != state.Secret || state.ControllerPort <= 0 || cfg.ControllerPort != state.ControllerPort {
		return nil, false
	}
	return cfg, true
}

func readMihomoPoolRuntimeConfig(aiHomeDir string) (*PoolRuntimeConfig, bool) {
	raw, err := os.ReadFile(filepath.Join(aiHomeDir, "run", "egress-pool", "config.json"))
	if err != nil {
		return nil, false
	}
	var doc struct {
		MixedPort          int                  `json:"mixed-port"`
		ExternalController string               `json:"external-controller"`
		Secret             string               `json:"secret"`
		Proxies            []json.RawMessage    `json:"proxies"`
		Listeners          []PoolConfigListener `json:"listeners"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false
	}
	cfg := &PoolRuntimeConfig{
		MixedPort: doc.MixedPort,
		Secret:    strings.TrimSpace(doc.Secret),
		LanePorts: make(map[int]int),
	}
	cfg.ControllerPort = parseControllerPort(doc.ExternalController)
	for _, item := range doc.Proxies {
		var m map[string]any
		if err := json.Unmarshal(item, &m); err != nil || m == nil {
			continue
		}
		proto := NormalizeProtocol(stringField(m["type"]))
		if proto == "ss" || proto == "shadowsocks" {
			proto = "ss"
		}
		cfg.Proxies = append(cfg.Proxies, PoolConfigProxy{
			Name:     stringField(m["name"]),
			Type:     NormalizeProtocol(stringField(m["type"])),
			Protocol: proto,
			Server:   stringField(m["server"]),
			Port:     ParsePortAny(m["port"]),
		})
	}
	for _, listener := range doc.Listeners {
		switch {
		case listener.Proxy == mihomoProbeGroup && listener.Port > 0:
			cfg.ProbePort = listener.Port
		case strings.HasPrefix(listener.Proxy, "LANE-") && listener.Port > 0:
			if idx, err := strconv.Atoi(strings.TrimPrefix(listener.Proxy, "LANE-")); err == nil && idx >= 0 {
				cfg.LanePorts[idx] = listener.Port
			}
		}
	}
	return cfg, true
}

func readSingBoxPoolRuntimeConfig(aiHomeDir string) (*PoolRuntimeConfig, bool) {
	raw, err := os.ReadFile(filepath.Join(aiHomeDir, "run", "egress-pool", "sing-box.json"))
	if err != nil {
		return nil, false
	}
	var doc struct {
		Inbounds []struct {
			Type       string `json:"type"`
			Tag        string `json:"tag"`
			ListenPort int    `json:"listen_port"`
		} `json:"inbounds"`
		Outbounds []struct {
			Type       string `json:"type"`
			Tag        string `json:"tag"`
			Server     string `json:"server"`
			ServerPort int    `json:"server_port"`
		} `json:"outbounds"`
		Experimental struct {
			ClashAPI struct {
				ExternalController string `json:"external_controller"`
				Secret             string `json:"secret"`
			} `json:"clash_api"`
		} `json:"experimental"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false
	}
	cfg := &PoolRuntimeConfig{
		Secret:    strings.TrimSpace(doc.Experimental.ClashAPI.Secret),
		LanePorts: make(map[int]int),
	}
	cfg.ControllerPort = parseControllerPort(doc.Experimental.ClashAPI.ExternalController)
	for _, inbound := range doc.Inbounds {
		if inbound.ListenPort <= 0 {
			continue
		}
		switch {
		case inbound.Tag == "aih-mixed" || (inbound.Tag == "" && inbound.Type == "mixed" && cfg.MixedPort == 0):
			cfg.MixedPort = inbound.ListenPort
		case inbound.Tag == "aih-probe":
			cfg.ProbePort = inbound.ListenPort
		case strings.HasPrefix(inbound.Tag, "aih-lane-"):
			if idx, err := strconv.Atoi(strings.TrimPrefix(inbound.Tag, "aih-lane-")); err == nil && idx >= 0 {
				cfg.LanePorts[idx] = inbound.ListenPort
			}
		}
	}
	for _, outbound := range doc.Outbounds {
		if !strings.HasPrefix(outbound.Tag, "node-") || outbound.Server == "" {
			continue
		}
		cfg.Proxies = append(cfg.Proxies, PoolConfigProxy{
			Name:     outbound.Tag,
			Type:     NormalizeProtocol(outbound.Type),
			Protocol: NormalizeProtocol(outbound.Type),
			Server:   outbound.Server,
			Port:     outbound.ServerPort,
		})
	}
	return cfg, true
}

func poolGlobalGroup(state *PoolStateFile) string {
	if state != nil {
		if group := strings.TrimSpace(state.GlobalGroup); group != "" {
			return group
		}
	}
	return mihomoGlobalGroup
}

func parseControllerPort(address string) int {
	_, portText, ok := strings.Cut(strings.TrimSpace(address), ":")
	if !ok {
		return 0
	}
	port, err := strconv.Atoi(strings.TrimSpace(portText))
	if err != nil || port <= 0 {
		return 0
	}
	return port
}

func parsePIDAny(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		if typed <= 0 || typed != float64(int(typed)) {
			return 0
		}
		return int(typed)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil || n <= 0 {
			return 0
		}
		return n
	default:
		return 0
	}
}

// ControllerClient 封装对本机回环 mihomo 控制端口的调用与无连接复用代理客户端。
type ControllerClient struct {
	Port       int
	Secret     string
	HTTPClient *http.Client
}

// NewControllerClient 构造控制端口客户端（仅允许访问 127.0.0.1）。
func NewControllerClient(port int, secret string, client *http.Client) *ControllerClient {
	if client == nil {
		client = &http.Client{Timeout: controllerTimeout}
	}
	return &ControllerClient{
		Port:       port,
		Secret:     strings.TrimSpace(secret),
		HTTPClient: client,
	}
}

func (c *ControllerClient) doJSON(ctx context.Context, method string, apiPath string, body any, target any, timeout time.Duration) error {
	if c == nil || c.Port <= 0 {
		return errors.New("controller_unavailable")
	}
	if timeout <= 0 {
		timeout = controllerTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d%s", c.Port, apiPath)
	req, err := http.NewRequestWithContext(reqCtx, method, endpoint, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("controller_http_%d", resp.StatusCode)
	}
	if target == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return json.Unmarshal(raw, target)
}

// Version 查询 /version 以确认控制端口就绪且密钥有效。
func (c *ControllerClient) Version(ctx context.Context) (bool, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/version", nil, &out, controllerTimeout); err != nil {
		return false, err
	}
	return true, nil
}

// GetProxies 查询 /proxies 全表。
func (c *ControllerClient) GetProxies(ctx context.Context) (map[string]ControllerProxyInfo, error) {
	var out struct {
		Proxies map[string]ControllerProxyInfo `json:"proxies"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/proxies", nil, &out, controllerTimeout); err != nil {
		return nil, err
	}
	return out.Proxies, nil
}

// SelectProxy 切换指定 select 策略组（如 GLOBAL、AIH-PROBE、LANE-0）的当前出站节点。
func (c *ControllerClient) SelectProxy(ctx context.Context, group string, nodeName string) error {
	escapedGroup := url.PathEscape(group)
	return c.doJSON(ctx, http.MethodPut, "/proxies/"+escapedGroup, map[string]string{"name": nodeName}, nil, controllerTimeout)
}

// ProbeDelay 调用 /proxies/{name}/delay 测速并检查连通性。
func (c *ControllerClient) ProbeDelay(ctx context.Context, nodeName string, probeURL string, timeoutMS int) (int64, error) {
	if strings.TrimSpace(probeURL) == "" {
		probeURL = defaultProbeURL
	}
	if timeoutMS <= 0 {
		timeoutMS = defaultProbeTimeoutMS
	}
	apiPath := fmt.Sprintf("/proxies/%s/delay?timeout=%d&url=%s",
		url.PathEscape(nodeName), timeoutMS, url.QueryEscape(probeURL))
	var out struct {
		Delay int64 `json:"delay"`
	}
	reqTimeout := time.Duration(timeoutMS)*time.Millisecond + 2*time.Second
	if err := c.doJSON(ctx, http.MethodGet, apiPath, nil, &out, reqTimeout); err != nil {
		return 0, err
	}
	if out.Delay <= 0 {
		return 0, errors.New("probe_unreachable")
	}
	return out.Delay, nil
}

// NewDirectOrProxiedHTTPClient 构造禁止连接复用的 HTTP 客户端，避免切换 AIH-PROBE 节点后误复用上一条 CONNECT 隧道。
func NewDirectOrProxiedHTTPClient(proxyURL string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	transport := &http.Transport{
		DisableKeepAlives: true,
		MaxIdleConns:      0,
		Proxy:             http.ProxyFromEnvironment,
	}
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed != "" {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid_proxy_url: %w", err)
		}
		transport.Proxy = http.ProxyURL(parsed)
	} else {
		// 直连明确不走环境变量代理。
		transport.Proxy = nil
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}, nil
}

// RemovePoolStateFile 删除 <aiHomeDir>/run/egress-pool/state.json（不存在时视为成功）。
func RemovePoolStateFile(aiHomeDir string) error {
	trimmed := strings.TrimSpace(aiHomeDir)
	if trimmed == "" {
		return nil
	}
	err := os.Remove(filepath.Join(trimmed, "run", "egress-pool", "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// IsIPLiteral 判断 host 是否为 IPv4/IPv6 字面量（无需经过 DNS 解析）。
func IsIPLiteral(host string) bool {
	trimmed := strings.TrimSpace(host)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if trimmed == "" {
		return false
	}
	return net.ParseIP(trimmed) != nil
}

// DNSQueryResult 表示 mihomo /dns/query 响应结构。
type DNSQueryResult struct {
	Answer []struct {
		Type int    `json:"type"`
		Data string `json:"data"`
		A    string `json:"A"`
		AAAA string `json:"AAAA"`
	} `json:"Answer"`
}

// PickResolvedAddress 从 /dns/query 响应中挑选第一个 A/AAAA 字面 IP 地址。
func (r DNSQueryResult) PickResolvedAddress() string {
	for _, rec := range r.Answer {
		if rec.Type != 0 && rec.Type != 1 && rec.Type != 28 {
			continue
		}
		if data := strings.TrimSpace(rec.Data); IsIPLiteral(data) {
			return data
		}
		if a := strings.TrimSpace(rec.A); IsIPLiteral(a) {
			return a
		}
		if aaaa := strings.TrimSpace(rec.AAAA); IsIPLiteral(aaaa) {
			return aaaa
		}
	}
	return ""
}

// DNSQuery 查询 mihomo 内置解析器解析 host 的真实地址。
func (c *ControllerClient) DNSQuery(ctx context.Context, host string, qtype string) (string, error) {
	if strings.TrimSpace(qtype) == "" {
		qtype = "A"
	}
	apiPath := fmt.Sprintf("/dns/query?name=%s&type=%s", url.QueryEscape(strings.TrimSpace(host)), url.QueryEscape(qtype))
	var out DNSQueryResult
	if err := c.doJSON(ctx, http.MethodGet, apiPath, nil, &out, controllerTimeout); err != nil {
		return "", err
	}
	return out.PickResolvedAddress(), nil
}

// ControllerPortAnswers 探测回环控制端口是否已有进程应答 HTTP（不带密钥，任何响应均算占用）。
func ControllerPortAnswers(ctx context.Context, port int, client *http.Client) bool {
	if port <= 0 {
		return false
	}
	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 1500 * time.Millisecond}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/version", port), nil)
	if err != nil {
		return false
	}
	resp, err := httpClient.Do(req)
	if err != nil || resp == nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

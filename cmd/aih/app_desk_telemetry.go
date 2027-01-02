package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// app_desk_telemetry.go：为 `aih app` 与 `aih` 驾驶舱采集 100% 真实运行态遥测数据：
// 1. 代理出口池车道映射（端口 -> 实际出口节点名称 / 协议 / 实时 RTT 延迟 / 握手延迟 / 策略 / 上游域名）
// 2. 进程树真实 CPU% 与内存 RSS（含子进程聚合）
// 3. 真实网络累计与实时吞吐率（macOS nettop 进程级 bytes_in / bytes_out + 代理引擎流量汇总）
// 4. 账号引用映射（accountRef -> Provider #ID 身份展示名）
// 严禁伪造任何延迟、流量或节点数据；采集不到时如实留空/标注。

type proxyLaneTelemetry struct {
	Index       int
	ProxyURL    string
	Port        string
	Strategy    string
	Upstream    string
	NodeName    string
	NodeID      string
	NodeLabel   string
	Protocol    string
	CountryCode string
	Server      string
	LatencyMS   int64
	HandshakeMS int64
	ProbeOK     bool
	ProbeAtMS   int64
	Blocked     string
	Accounts    []string
}

type proxyPoolTelemetry struct {
	Available         bool
	Ready             bool
	NodeCount         int
	HealthyNodes      int
	LaneSlots         int
	LaneCount         int
	ActiveNodeName    string
	ActiveNodeLabel   string
	ActiveProtocol    string
	ActiveLatencyMS   int64
	ActiveHandshakeMS int64
	ActiveProbeOK     bool
	ByPort            map[string]proxyLaneTelemetry
	ByAccount         map[string]proxyLaneTelemetry
	Lanes             []proxyLaneTelemetry
	UpdatedAt         time.Time
}

type instanceLiveMetrics struct {
	CPUPct        float64
	RSSBytes      int64
	BytesIn       int64
	BytesOut      int64
	RateInBPS     float64
	RateOutBPS    float64
	HasNet        bool
	HasRate       bool
	TCPDialMS     int64 // 仅当出口不在出口池车道中时用真实 TCP 建连耗时兜底
	HasTCPDial    bool
	ResolvedNode  string
	ResolvedProto string
	ResolvedRTTMS int64
	ResolvedProbe bool
	LaneInfo      string
	AccountLabel  string
}

type hostTrafficSnapshot struct {
	SampledAt     time.Time
	ByInstance    map[string]instanceLiveMetrics
	EngineIn      int64
	EngineOut     int64
	TotalIn       int64
	TotalOut      int64
	HasNet        bool
	RawBytesByPID map[int][2]int64
}

// collectProxyPoolTelemetry 从本机管理面 /v1/management/webui/egress-pool（毫秒级 loopback）
// 读取真实出口池节点、各代理端口车道绑定与实时探活 RTT 延迟；服务未启动时降级读本地 state/node-health 文件。
func collectProxyPoolTelemetry(ctx context.Context, aiHome string, runtime commandRuntime) proxyPoolTelemetry {
	out := proxyPoolTelemetry{
		ByPort:    make(map[string]proxyLaneTelemetry),
		ByAccount: make(map[string]proxyLaneTelemetry),
		UpdatedAt: time.Now(),
	}
	if apiRes, ok := fetchEgressPoolFromLocalAPI(ctx, aiHome, runtime); ok {
		return apiRes
	}
	return readEgressPoolLocalFallback(aiHome, out)
}

func fetchEgressPoolFromLocalAPI(ctx context.Context, aiHome string, runtime commandRuntime) (proxyPoolTelemetry, bool) {
	key := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY"))
	if key == "" && aiHome != "" {
		if raw, err := os.ReadFile(filepath.Join(aiHome, "run", "proxy", "management.key")); err == nil {
			key = strings.TrimSpace(string(raw))
		}
	}
	if key == "" {
		return proxyPoolTelemetry{}, false
	}
	baseURL := resolveManagementBaseURL(runtime)
	if baseURL == "" {
		baseURL = "http://127.0.0.1:9527"
	}
	reqCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/v1/management/webui/egress-pool", nil)
	if err != nil {
		return proxyPoolTelemetry{}, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Timeout:   700 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		return proxyPoolTelemetry{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return proxyPoolTelemetry{}, false
	}
	var payload struct {
		OK        bool `json:"ok"`
		Available bool `json:"available"`
		Status    *struct {
			Ready           bool   `json:"ready"`
			NodeCount       int    `json:"nodeCount"`
			ActiveNode      string `json:"activeNode"`
			ActiveNodeLabel string `json:"activeNodeLabel"`
			LaneSlots       int    `json:"laneSlots"`
			LaneCount       int    `json:"laneCount"`
			Lanes           []struct {
				Index        int      `json:"index"`
				ProxyURL     string   `json:"proxyUrl"`
				ActiveNode   string   `json:"activeNode"`
				ActiveNodeID string   `json:"activeNodeId"`
				Strategy     string   `json:"strategy"`
				Upstream     string   `json:"upstream"`
				Blocked      string   `json:"blocked"`
				Accounts     []string `json:"accounts"`
			} `json:"lanes"`
		} `json:"status"`
		Nodes []struct {
			Name        string `json:"name"`
			NodeID      string `json:"nodeId"`
			Label       string `json:"label"`
			Protocol    string `json:"protocol"`
			Server      string `json:"server"`
			CountryCode string `json:"countryCode"`
			Blocked     bool   `json:"blocked"`
			Cooling     bool   `json:"cooling"`
			Probe       *struct {
				OK          bool  `json:"ok"`
				LatencyMS   int64 `json:"latencyMs"`
				HandshakeMS int64 `json:"handshakeMs"`
				AtMS        int64 `json:"at"`
			} `json:"probe"`
		} `json:"nodes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil || !payload.OK {
		return proxyPoolTelemetry{}, false
	}
	res := proxyPoolTelemetry{
		Available: payload.Available,
		ByPort:    make(map[string]proxyLaneTelemetry),
		ByAccount: make(map[string]proxyLaneTelemetry),
		UpdatedAt: time.Now(),
	}
	type nodeInfo struct {
		label, proto, country, server, id string
		latencyMS, handshakeMS, atMS      int64
		probeOK                           bool
	}
	byName := make(map[string]nodeInfo, len(payload.Nodes))
	byID := make(map[string]nodeInfo, len(payload.Nodes))
	for _, n := range payload.Nodes {
		res.NodeCount++
		if !n.Blocked && !n.Cooling {
			res.HealthyNodes++
		}
		ni := nodeInfo{
			label:   terminalRegionLabel(strings.TrimSpace(n.Label)),
			proto:   strings.TrimSpace(n.Protocol),
			country: strings.ToUpper(strings.TrimSpace(n.CountryCode)),
			server:  strings.TrimSpace(n.Server),
			id:      strings.TrimSpace(n.NodeID),
		}
		if ni.label == "" {
			ni.label = n.Name
		}
		if n.Probe != nil {
			ni.probeOK = n.Probe.OK
			ni.latencyMS = n.Probe.LatencyMS
			ni.handshakeMS = n.Probe.HandshakeMS
			ni.atMS = n.Probe.AtMS
		}
		if n.Name != "" {
			byName[n.Name] = ni
		}
		if n.NodeID != "" {
			byID[n.NodeID] = ni
		}
	}
	if payload.Status != nil {
		st := payload.Status
		res.Ready = st.Ready
		res.LaneSlots = st.LaneSlots
		res.LaneCount = st.LaneCount
		if st.NodeCount > res.NodeCount {
			res.NodeCount = st.NodeCount
		}
		res.ActiveNodeName = st.ActiveNode
		res.ActiveNodeLabel = terminalRegionLabel(strings.TrimSpace(st.ActiveNodeLabel))
		if ni, ok := byName[st.ActiveNode]; ok {
			if res.ActiveNodeLabel == "" {
				res.ActiveNodeLabel = ni.label
			}
			res.ActiveProtocol = ni.proto
			res.ActiveLatencyMS = ni.latencyMS
			res.ActiveHandshakeMS = ni.handshakeMS
			res.ActiveProbeOK = ni.probeOK
		}
		for _, lane := range st.Lanes {
			port := proxyPort(lane.ProxyURL)
			ni, ok := byName[lane.ActiveNode]
			if !ok && lane.ActiveNodeID != "" {
				ni, ok = byID[lane.ActiveNodeID]
			}
			lt := proxyLaneTelemetry{
				Index:       lane.Index,
				ProxyURL:    sanitizeProxyURL(lane.ProxyURL),
				Port:        port,
				Strategy:    strings.TrimSpace(lane.Strategy),
				Upstream:    strings.TrimSpace(lane.Upstream),
				NodeName:    lane.ActiveNode,
				NodeID:      lane.ActiveNodeID,
				NodeLabel:   ni.label,
				Protocol:    ni.proto,
				CountryCode: ni.country,
				Server:      ni.server,
				LatencyMS:   ni.latencyMS,
				HandshakeMS: ni.handshakeMS,
				ProbeOK:     ni.probeOK,
				ProbeAtMS:   ni.atMS,
				Blocked:     strings.TrimSpace(lane.Blocked),
				Accounts:    append([]string(nil), lane.Accounts...),
			}
			if port != "" {
				res.ByPort[port] = lt
				res.Lanes = append(res.Lanes, lt)
			}
			for _, acct := range lane.Accounts {
				if acct != "" && port != "" {
					res.ByAccount[acct] = lt
				}
			}
		}
		sort.Slice(res.Lanes, func(i, j int) bool { return res.Lanes[i].Index < res.Lanes[j].Index })
	}
	return res, true
}

func readEgressPoolLocalFallback(aiHome string, out proxyPoolTelemetry) proxyPoolTelemetry {
	if aiHome == "" {
		return out
	}
	raw, err := os.ReadFile(filepath.Join(aiHome, "run", "egress-pool", "node-health.json"))
	if err != nil {
		return out
	}
	var ledger struct {
		Nodes map[string]struct {
			Probe *struct {
				OK          bool  `json:"ok"`
				LatencyMS   int64 `json:"latencyMs"`
				HandshakeMS int64 `json:"handshakeMs"`
			} `json:"probe"`
		} `json:"nodes"`
	}
	if json.Unmarshal(raw, &ledger) != nil {
		return out
	}
	out.Available = len(ledger.Nodes) > 0
	out.NodeCount = len(ledger.Nodes)
	for _, item := range ledger.Nodes {
		if item.Probe != nil && item.Probe.OK {
			out.HealthyNodes++
		}
	}
	return out
}

// resolveInstanceProxyInfo 把实例的代理地址、出口池车道、常驻代理状态合成为清晰可读的节点/协议/延迟信息。
func resolveInstanceProxyInfo(
	inst appsessions.Instance,
	pool proxyPoolTelemetry,
	resident proxycontrol.Status,
	tcpRTT map[string]int64,
) (nodeLabel, proto string, latencyMS int64, probeOK bool, laneDesc string) {
	port := proxyPort(inst.ProxyURL)
	if port != "" {
		if lane, ok := pool.ByPort[port]; ok {
			nodeLabel = lane.NodeLabel
			proto = lane.Protocol
			latencyMS = lane.LatencyMS
			probeOK = lane.ProbeOK
			if lane.Index > 0 && lane.Upstream != "" {
				laneDesc = fmt.Sprintf("L%d → %s", lane.Index, lane.Upstream)
			} else if lane.Index > 0 && lane.Strategy != "" {
				laneDesc = fmt.Sprintf("L%d %s", lane.Index, lane.Strategy)
			} else if lane.Upstream != "" {
				laneDesc = "→ " + lane.Upstream
			}
			return
		}
	}
	if inst.AccountRef != "" && inst.Proxied {
		if lane, ok := pool.ByAccount[inst.AccountRef]; ok {
			nodeLabel = lane.NodeLabel
			proto = lane.Protocol
			latencyMS = lane.LatencyMS
			probeOK = lane.ProbeOK
			if lane.Upstream != "" {
				laneDesc = fmt.Sprintf("Lane #%d · %s → %s", lane.Index, lane.Strategy, lane.Upstream)
			}
			return
		}
	}
	// 匹配常驻代理入口
	if inst.Proxied && resident.Running && resident.HTTPURL != "" && port != "" && port == proxyPort(resident.HTTPURL) {
		nodeLabel = terminalRegionLabel(strings.TrimSpace(resident.LeaseName))
		if nodeLabel == "" && pool.ActiveNodeLabel != "" {
			nodeLabel = pool.ActiveNodeLabel
		}
		proto = pool.ActiveProtocol
		if pool.ActiveLatencyMS > 0 {
			latencyMS = pool.ActiveLatencyMS
			probeOK = pool.ActiveProbeOK
		}
		laneDesc = "常驻代理入口"
		if resident.InPlace {
			laneDesc += " · 原地热切"
		}
		return
	}
	if inst.Proxied {
		if inst.ProxyRegion != "" {
			cc := strings.ToUpper(strings.TrimSpace(inst.ProxyCountry))
			if cc != "" {
				nodeLabel = fmt.Sprintf("[%s] %s", cc, inst.ProxyRegion)
			} else {
				nodeLabel = inst.ProxyRegion
			}
		} else if inst.ProxySelector != "" {
			nodeLabel = terminalRegionLabel(inst.ProxySelector)
		} else if u, err := url.Parse(strings.TrimSpace(inst.ProxyURL)); err == nil && u.Host != "" {
			nodeLabel = u.Host
			proto = strings.ToLower(u.Scheme)
		}
		if rtt, ok := tcpRTT[strings.TrimSpace(inst.ProxyURL)]; ok && rtt >= 0 {
			latencyMS = rtt
			probeOK = inst.ProxyHealth != "down"
		}
	}
	return
}

// probeUniqueProxyTCPDial 仅对未命中出口池探活记录的代理端口执行轻量 TCP 建连耗时测量（并行、300ms 上限）。
func probeUniqueProxyTCPDial(ctx context.Context, instances []appsessions.Instance, pool proxyPoolTelemetry) map[string]int64 {
	urls := make(map[string]struct{})
	for _, inst := range instances {
		if !inst.Proxied || strings.TrimSpace(inst.ProxyURL) == "" {
			continue
		}
		if p := proxyPort(inst.ProxyURL); p != "" {
			if _, known := pool.ByPort[p]; known {
				continue
			}
		}
		urls[strings.TrimSpace(inst.ProxyURL)] = struct{}{}
	}
	if len(urls) == 0 {
		return nil
	}
	out := make(map[string]int64, len(urls))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for raw := range urls {
		wg.Add(1)
		go func(raw string) {
			defer wg.Done()
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" {
				return
			}
			host := u.Host
			if u.Port() == "" {
				host = net.JoinHostPort(u.Hostname(), "80")
			}
			t0 := time.Now()
			d := net.Dialer{Timeout: 300 * time.Millisecond}
			c, err := d.DialContext(ctx, "tcp", host)
			if err != nil {
				return
			}
			_ = c.Close()
			ms := time.Since(t0).Milliseconds()
			if ms < 1 {
				ms = 1
			}
			mu.Lock()
			out[raw] = ms
			mu.Unlock()
		}(raw)
	}
	wg.Wait()
	return out
}

// collectHostProcTelemetry 采集每个追踪实例（含子进程树）的真实 CPU%、RSS 内存与网络字节统计。
func collectHostProcTelemetry(
	ctx context.Context,
	instances []appsessions.Instance,
	prev *hostTrafficSnapshot,
) hostTrafficSnapshot {
	now := time.Now()
	snap := hostTrafficSnapshot{
		SampledAt:     now,
		ByInstance:    make(map[string]instanceLiveMetrics, len(instances)),
		RawBytesByPID: make(map[int][2]int64),
	}
	if goruntime.GOOS == "windows" {
		return snap
	}

	// 1. 一次 ps 读取所有 PID 的父子关系、CPU% 与 RSS（~8ms）
	children := make(map[int][]int)
	procCPU := make(map[int]float64)
	procRSS := make(map[int]int64)
	psCtx, psCancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer psCancel()
	if out, err := exec.CommandContext(psCtx, "ps", "-eo", "pid=,ppid=,pcpu=,rss=").Output(); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(out)))
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 {
				continue
			}
			pid, err1 := strconv.Atoi(fields[0])
			ppid, err2 := strconv.Atoi(fields[1])
			if err1 != nil || err2 != nil || pid <= 0 {
				continue
			}
			children[ppid] = append(children[ppid], pid)
			if cpu, err := strconv.ParseFloat(fields[2], 64); err == nil {
				procCPU[pid] = cpu
			}
			if rssKB, err := strconv.ParseInt(fields[3], 10, 64); err == nil && rssKB > 0 {
				procRSS[pid] = rssKB * 1024
			}
		}
	}

	// 2. macOS 下用 nettop -P -L 1 -J bytes_in,bytes_out 读取真实进程级累计流量（~15ms）
	if goruntime.GOOS == "darwin" {
		ntCtx, ntCancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		defer ntCancel()
		if out, err := exec.CommandContext(ntCtx, "nettop", "-P", "-L", "1", "-J", "bytes_in,bytes_out").Output(); err == nil {
			sc := bufio.NewScanner(strings.NewReader(string(out)))
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" || strings.HasPrefix(line, ",") {
					continue
				}
				parts := strings.Split(line, ",")
				if len(parts) < 3 {
					continue
				}
				namePID := strings.TrimSpace(parts[0])
				dot := strings.LastIndex(namePID, ".")
				if dot <= 0 || dot+1 >= len(namePID) {
					continue
				}
				pid, err := strconv.Atoi(namePID[dot+1:])
				if err != nil || pid <= 0 {
					continue
				}
				inB, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
				outB, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
				if inB < 0 {
					inB = 0
				}
				if outB < 0 {
					outB = 0
				}
				snap.RawBytesByPID[pid] = [2]int64{inB, outB}
				snap.HasNet = true
				low := strings.ToLower(namePID[:dot])
				if strings.Contains(low, "mihomo") || strings.Contains(low, "singbox") || strings.Contains(low, "sing-box") || strings.Contains(low, "aih-engine") {
					snap.EngineIn += inB
					snap.EngineOut += outB
				}
			}
		}
	}

	// 汇总每个实例及其后代进程树
	collectTree := func(roots []int) []int {
		seen := make(map[int]bool)
		queue := make([]int, 0, len(roots)*2)
		for _, r := range roots {
			if r > 0 && !seen[r] {
				seen[r] = true
				queue = append(queue, r)
			}
		}
		for i := 0; i < len(queue); i++ {
			cur := queue[i]
			for _, ch := range children[cur] {
				if !seen[ch] {
					seen[ch] = true
					queue = append(queue, ch)
				}
			}
		}
		return queue
	}

	var elapsedSec float64
	if prev != nil && !prev.SampledAt.IsZero() {
		if dt := now.Sub(prev.SampledAt).Seconds(); dt >= 0.25 {
			elapsedSec = dt
		}
	}

	for _, inst := range instances {
		pids := collectTree(inst.PIDs)
		var m instanceLiveMetrics
		for _, pid := range pids {
			m.CPUPct += procCPU[pid]
			m.RSSBytes += procRSS[pid]
			if pair, ok := snap.RawBytesByPID[pid]; ok {
				m.BytesIn += pair[0]
				m.BytesOut += pair[1]
				m.HasNet = true
			}
		}
		if elapsedSec > 0 && prev != nil {
			if pm, ok := prev.ByInstance[inst.ID]; ok && pm.HasNet && m.HasNet {
				if dIn := m.BytesIn - pm.BytesIn; dIn >= 0 {
					m.RateInBPS = float64(dIn) / elapsedSec
				}
				if dOut := m.BytesOut - pm.BytesOut; dOut >= 0 {
					m.RateOutBPS = float64(dOut) / elapsedSec
				}
				m.HasRate = true
			}
		}
		snap.TotalIn += m.BytesIn
		snap.TotalOut += m.BytesOut
		snap.ByInstance[inst.ID] = m
	}
	return snap
}

// loadAppAccountLabels 一次性读取本机账号索引，把 accountRef 映射为直观身份标签（如 `Codex #47 · user@mail`）。
func loadAppAccountLabels(ctx context.Context, runtime commandRuntime) map[string]string {
	out := make(map[string]string)
	src, err := newLSListSource(ctx, runtime, lsOptions{})
	if err != nil {
		return out
	}
	data, err := src.load(ctx, false)
	if err != nil || data == nil {
		return out
	}
	for _, a := range lsBaseAccounts(data) {
		ref := strings.TrimSpace(a.Account.AccountRef)
		if ref == "" {
			continue
		}
		who := fmt.Sprintf("%s #%d", ofBrandOf(a.Account.Provider).name, a.Account.CLIAccountID)
		ident := strings.TrimSpace(a.Account.Email)
		if ident == "" {
			ident = strings.TrimSpace(a.Account.DisplayName)
		}
		if ident != "" && !strings.EqualFold(ident, a.Account.Provider) {
			who += " · " + ident
		}
		out[ref] = who
	}
	return out
}

func formatNetBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	const (
		kb = 1024.0
		mb = 1024.0 * kb
		gb = 1024.0 * mb
	)
	fb := float64(b)
	switch {
	case fb >= gb:
		return fmt.Sprintf("%.2f GB", fb/gb)
	case fb >= 100*mb:
		return fmt.Sprintf("%.0f MB", fb/mb)
	case fb >= mb:
		return fmt.Sprintf("%.1f MB", fb/mb)
	case fb >= kb:
		return fmt.Sprintf("%.0f KB", fb/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatNetRate(bps float64) string {
	if bps < 1 {
		return "0 B/s"
	}
	const (
		kb = 1024.0
		mb = 1024.0 * kb
	)
	switch {
	case bps >= mb:
		return fmt.Sprintf("%.1f MB/s", bps/mb)
	case bps >= 10*kb:
		return fmt.Sprintf("%.0f KB/s", bps/kb)
	case bps >= kb:
		return fmt.Sprintf("%.1f KB/s", bps/kb)
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
}

func formatMemBytes(b int64) string {
	if b <= 0 {
		return "—"
	}
	mb := float64(b) / (1024 * 1024)
	if mb >= 1024 {
		return fmt.Sprintf("%.1fG", mb/1024)
	}
	return fmt.Sprintf("%.0fM", mb)
}

func rttToneRGB(latencyMS int64, ok bool) [3]int {
	if !ok || latencyMS <= 0 {
		return ofWarn
	}
	switch {
	case latencyMS < 280:
		return ofGood
	case latencyMS < 750:
		return ofPink
	default:
		return ofWarn
	}
}

func appProviderKey(inst appsessions.Instance) string {
	low := strings.ToLower(strings.TrimSpace(inst.AppID + " " + inst.Name))
	switch {
	case strings.Contains(low, "codebuddycn"):
		return "codebuddycn"
	case strings.Contains(low, "codebuddy"):
		return "codebuddy"
	case strings.Contains(low, "workbuddy"):
		return "workbuddy"
	case strings.Contains(low, "codex"):
		return "codex"
	case strings.Contains(low, "claude"):
		return "claude"
	case strings.Contains(low, "opencode"):
		return "opencode"
	case strings.Contains(low, "agy") || strings.Contains(low, "antigravity"):
		return "agy"
	case strings.Contains(low, "gemini"):
		return "gemini"
	case strings.Contains(low, "qoder"):
		return "qoder"
	case strings.Contains(low, "grok"):
		return "grok"
	case strings.Contains(low, "zcode"):
		return "zcode"
	default:
		return ""
	}
}

// formatResidentEgressLabel 合并常驻代理状态与出口池探活数据，输出清晰可读的代理摘要。
func formatResidentEgressLabel(status proxycontrol.Status, pool proxyPoolTelemetry) (label string, latencyMS int64, healthy bool) {
	if status.Running && strings.TrimSpace(status.LeaseName) != "" {
		label = terminalRegionLabel(strings.TrimSpace(status.LeaseName))
		if pool.ActiveLatencyMS > 0 {
			latencyMS = pool.ActiveLatencyMS
		}
		healthy = status.LeaseActive || pool.ActiveProbeOK
		return
	}
	if pool.Available && pool.ActiveNodeLabel != "" {
		label = pool.ActiveNodeLabel
		latencyMS = pool.ActiveLatencyMS
		healthy = pool.Ready && (pool.ActiveProbeOK || pool.HealthyNodes > 0)
		return
	}
	return "", 0, false
}

// resolveRegionFromLabel 从节点标签解析国家代码与中文地区名（兜底展示）。
func resolveRegionFromLabel(label string) string {
	cc, city := proxyregion.ParseNodeLabel(label)
	return proxyregion.RegionLabel(cc, city)
}

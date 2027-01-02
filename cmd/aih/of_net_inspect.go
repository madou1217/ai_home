package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/nettrace"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// of_net_inspect.go：面向 `aih app` 应用详情与 `aih proxy pool` 代理详情的统一实况观测与端到端归因引擎。
// 数据 100% 来自真实运行态（绝不伪造任何连接、流量或追踪记录）：
//   1. 宿主机进程树与内核套接字核验（ps + lsof -nP -i），精确判定每条连接是否走 AIH 代理 / 网关 / 系统代理 / 外部 TUN / 直连旁路
//   2. 代理内核实况流（GET /v1/management/webui/network/traffic/live → mihomo/sing-box /connections + inFlight）
//   3. AIH Provider 与全局网络请求追踪账本（GET /v1/management/webui/network/traffic → network_traffic_traces）
//   4. 跨层端到端关联：App PID ↔ 本地代理端口 ↔ 车道 LANE-N ↔ 出口节点/出口IP ↔ AIH Provider/账号/模型

type sockRouteKind int

const (
	sockRouteAIHProxy sockRouteKind = iota
	sockRouteBypass
	sockRouteAIHGateway
	sockRouteSysProxy
	sockRouteExternalTUN
	sockRouteDirect
	sockRouteLocalIPC
	sockRouteListen
)

type appProcNode struct {
	PID      int
	PPID     int
	Command  string
	CPUPct   float64
	RSSBytes int64
}

type procSocketEntry struct {
	PID       int
	Command   string
	Proto     string // TCP / UDP
	Local     string
	Remote    string
	State     string // ESTABLISHED / LISTEN / CLOSE_WAIT / ...
	RouteKind sockRouteKind
	RouteNote string // 如 "L3 :56800 → [US] United States | 03" / "clash-verge TUN"
}

type appInspectSnapshot struct {
	InstanceID     string
	SampledAt      time.Time
	Procs          []appProcNode
	Sockets        []procSocketEntry
	LiveFlows      []enrichedPoolConn
	Traces         []nettrace.TraceRecord
	Host           nettrace.HostNetworkSnapshot
	ProxiedConns   int
	BypassConns    int
	GatewayConns   int
	SysProxyConns  int
	TUNConns       int
	DirectConns    int
	LocalIPCConns  int
	ListenConns    int
	VerdictText    string
	VerdictRGB     [3]int
	SocketAvail    bool
	TraceAvail     bool
}

type enrichedPoolConn struct {
	Conn       nettrace.PoolConnectionView
	Port       string
	AppName    string
	AppPID     int
	OriginText string // 如 "⬡ codex CLI · Codex #43" 或 "AIH 内部/车道"
	OriginKind string // "app" | "provider" | "lane"
	CleanLabel string // 清理国旗 Emoji 后的 "[US] United States | 03"
}

type proxyTrafficSnapshot struct {
	SampledAt   time.Time
	Host        nettrace.HostNetworkSnapshot
	InFlight    []nettrace.InFlightView
	Connections []enrichedPoolConn
	Traces      []nettrace.TraceRecord
	Summary     nettrace.Summary
	LiveOK      bool
	TraceOK     bool
}

func resolveLocalMgmtAuth(aiHome string, runtime commandRuntime) (string, string) {
	key := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY"))
	if key == "" && aiHome != "" {
		if raw, err := os.ReadFile(filepath.Join(aiHome, "run", "proxy", "management.key")); err == nil {
			key = strings.TrimSpace(string(raw))
		}
	}
	baseURL := strings.TrimSpace(resolveManagementBaseURL(runtime))
	if baseURL == "" {
		baseURL = "http://127.0.0.1:9527"
	}
	return strings.TrimRight(baseURL, "/"), key
}

func mgmtPortFromBaseURL(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "9527"
	}
	if p := u.Port(); p != "" {
		return p
	}
	return "9527"
}

func fetchLiveNetTrafficAPI(ctx context.Context, aiHome string, runtime commandRuntime) (nettrace.LiveSnapshot, bool) {
	baseURL, key := resolveLocalMgmtAuth(aiHome, runtime)
	if key == "" {
		return nettrace.LiveSnapshot{}, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1100*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/v1/management/webui/network/traffic/live", nil)
	if err != nil {
		return nettrace.LiveSnapshot{}, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Timeout:   1100 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nettrace.LiveSnapshot{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nettrace.LiveSnapshot{}, false
	}
	var payload struct {
		OK              bool                        `json:"ok"`
		GeneratedAtMS   int64                       `json:"generatedAtMs"`
		Host            nettrace.HostNetworkSnapshot `json:"host"`
		InFlight        []nettrace.InFlightView     `json:"inFlight"`
		PoolConnections []nettrace.PoolConnectionView `json:"poolConnections"`
	}
	if json.NewDecoder(resp.Body).Decode(&payload) != nil || !payload.OK {
		return nettrace.LiveSnapshot{}, false
	}
	return nettrace.LiveSnapshot{
		GeneratedAtMS:   payload.GeneratedAtMS,
		Host:            payload.Host,
		InFlight:        payload.InFlight,
		PoolConnections: payload.PoolConnections,
	}, true
}

func fetchNetTracesAPI(ctx context.Context, aiHome string, runtime commandRuntime, q url.Values) ([]nettrace.TraceRecord, nettrace.Summary, bool) {
	baseURL, key := resolveLocalMgmtAuth(aiHome, runtime)
	if key == "" {
		return nil, nettrace.Summary{}, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	endpoint := baseURL + "/v1/management/webui/network/traffic"
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nettrace.Summary{}, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Timeout:   1200 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nettrace.Summary{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nettrace.Summary{}, false
	}
	var payload struct {
		OK      bool                   `json:"ok"`
		Items   []nettrace.TraceRecord `json:"items"`
		Summary nettrace.Summary       `json:"summary"`
	}
	if json.NewDecoder(resp.Body).Decode(&payload) != nil || !payload.OK {
		return nil, nettrace.Summary{}, false
	}
	return payload.Items, payload.Summary, true
}

// enrichPoolConnections 将 mihomo/sing-box 实况连接与本地车道、运行中 aih app 实例、AIH 账号表交叉归因。
func enrichPoolConnections(
	conns []nettrace.PoolConnectionView,
	lanes []proxyLaneTelemetry,
	instances []appsessions.Instance,
	accountLabels map[string]string,
) []enrichedPoolConn {
	laneByTag := make(map[string]proxyLaneTelemetry, len(lanes))
	for _, ln := range lanes {
		laneByTag[fmt.Sprintf("LANE-%d", ln.Index)] = ln
	}
	instByPort := make(map[string]appsessions.Instance, len(instances))
	for _, inst := range instances {
		if p := proxyPort(inst.ProxyURL); p != "" {
			instByPort[p] = inst
		}
	}

	out := make([]enrichedPoolConn, 0, len(conns))
	for _, c := range conns {
		laneTag := strings.ToUpper(strings.TrimSpace(c.Lane))
		ln, hasLane := laneByTag[laneTag]
		port := ""
		if hasLane {
			port = ln.Port
		}
		cleanLabel := terminalRegionLabel(c.NodeLabel)
		if cleanLabel == "" {
			cleanLabel = nonEmptyOr(c.NodeLabel, c.NodeTag)
		}

		appName := ""
		appPID := 0
		originText := ""
		originKind := "lane"

		// 1. 最高优先级：匹配通过 aih app 绑定到该车道端口的真实进程
		if port != "" {
			if inst, ok := instByPort[port]; ok {
				appName = inst.Name
				if len(inst.PIDs) > 0 {
					appPID = inst.PIDs[0]
				}
				originText = inst.Name
				if acct := strings.TrimSpace(accountLabels[strings.TrimSpace(inst.AccountRef)]); acct != "" {
					originText += " · " + acct
				}
				originKind = "app"
			}
		}
		// 2. 次优先级：nettrace 自身归因的 Provider / AccountRef
		if originText == "" && (c.AccountRef != "" || c.Provider != "") {
			if acct := strings.TrimSpace(accountLabels[strings.TrimSpace(c.AccountRef)]); acct != "" {
				originText = acct
			} else if c.Provider != "" {
				originText = ofBrandOf(c.Provider).name
				if c.AccountRef != "" {
					originText += " · " + shortSessionID(c.AccountRef)
				}
			} else {
				originText = shortSessionID(c.AccountRef)
			}
			originKind = "provider"
		}
		// 3. 再次优先级：egress-pool 车道已绑定的账号集合或上游域名提示
		if originText == "" && hasLane {
			if len(ln.Accounts) > 0 {
				if acct := strings.TrimSpace(accountLabels[strings.TrimSpace(ln.Accounts[0])]); acct != "" {
					originText = acct
					originKind = "provider"
				} else {
					originText = shortSessionID(ln.Accounts[0])
					originKind = "provider"
				}
			} else if ln.Upstream != "" {
				originText = "车道 " + ln.Upstream
			}
		}
		if originText == "" {
			if laneTag != "" {
				originText = laneTag
			} else {
				originText = "出口池流量"
			}
		}

		out = append(out, enrichedPoolConn{
			Conn:       c,
			Port:       port,
			AppName:    appName,
			AppPID:     appPID,
			OriginText: originText,
			OriginKind: originKind,
			CleanLabel: cleanLabel,
		})
	}
	return out
}

// collectProxyTrafficSnapshot 采集代理出口池全局实时流与近期 AIH Provider 追踪记录。
func collectProxyTrafficSnapshot(
	ctx context.Context,
	aiHome string,
	runtime commandRuntime,
	lanes []proxyLaneTelemetry,
	accountLabels map[string]string,
) proxyTrafficSnapshot {
	snap := proxyTrafficSnapshot{SampledAt: time.Now()}
	live, liveOK := fetchLiveNetTrafficAPI(ctx, aiHome, runtime)
	snap.LiveOK = liveOK
	snap.Host = live.Host
	snap.InFlight = live.InFlight

	var running []appsessions.Instance
	if aiHome != "" {
		if all, err := appsessions.New(aiHome).List(ctx); err == nil {
			running, _ = appsessions.SplitActive(all)
		}
	}
	if liveOK {
		snap.Connections = enrichPoolConnections(live.PoolConnections, lanes, running, accountLabels)
	}

	q := url.Values{}
	q.Set("limit", "120")
	traces, summary, traceOK := fetchNetTracesAPI(ctx, aiHome, runtime, q)
	snap.TraceOK = traceOK
	snap.Traces = traces
	snap.Summary = summary
	return snap
}

// collectAppInspectSnapshot 为单个运行中的应用实例采集完整端到端核验快照：
// 进程树 + 内核真实套接字分类（lsof）+ 对应代理车道实时连接 + 关联的 AIH Provider 请求追踪。
func collectAppInspectSnapshot(
	ctx context.Context,
	aiHome string,
	runtime commandRuntime,
	inst appsessions.Instance,
	pool proxyPoolTelemetry,
	accountLabels map[string]string,
) appInspectSnapshot {
	snap := appInspectSnapshot{
		InstanceID: inst.ID,
		SampledAt:  time.Now(),
	}
	baseURL, _ := resolveLocalMgmtAuth(aiHome, runtime)
	mgmtPort := mgmtPortFromBaseURL(baseURL)

	// 1. 拉取 live 宿主机网络环境（系统代理端口 / 外部 TUN / mihomo 实况连接）
	live, liveOK := fetchLiveNetTrafficAPI(ctx, aiHome, runtime)
	snap.Host = live.Host
	sysProxyPort := ""
	if live.Host.SystemProxyEnabled {
		sysProxyPort = proxyPort(live.Host.SystemProxyURL)
	}

	// 2. 枚举进程树 + 采集真实内核套接字
	instPort := proxyPort(inst.ProxyURL)
	procs, treePIDs := collectProcessTreeInfo(ctx, inst.PIDs)
	snap.Procs = procs
	if len(treePIDs) > 0 && goruntime.GOOS != "windows" {
		sockets, ok := collectPIDTreeSockets(ctx, treePIDs, inst, instPort, mgmtPort, sysProxyPort, pool, live.Host)
		snap.Sockets = sockets
		snap.SocketAvail = ok
		for _, sk := range sockets {
			switch sk.RouteKind {
			case sockRouteAIHProxy:
				snap.ProxiedConns++
			case sockRouteBypass:
				snap.BypassConns++
			case sockRouteAIHGateway:
				snap.GatewayConns++
			case sockRouteSysProxy:
				snap.SysProxyConns++
			case sockRouteExternalTUN:
				snap.TUNConns++
			case sockRouteDirect:
				snap.DirectConns++
			case sockRouteLocalIPC:
				snap.LocalIPCConns++
			case sockRouteListen:
				snap.ListenConns++
			}
		}
	}

	// 3. 关联 mihomo 实时流（匹配本实例绑定端口对应的车道）
	if liveOK && instPort != "" {
		enriched := enrichPoolConnections(live.PoolConnections, pool.Lanes, []appsessions.Instance{inst}, accountLabels)
		for _, ec := range enriched {
			if ec.Port == instPort {
				snap.LiveFlows = append(snap.LiveFlows, ec)
			}
		}
	}

	// 4. 关联 AIH network_traffic_traces（按 AccountRef 精确查询，并补充端口/Provider 匹配）
	q := url.Values{}
	q.Set("limit", "80")
	if ref := strings.TrimSpace(inst.AccountRef); ref != "" {
		q.Set("accountRef", ref)
	} else if prov := inferAppProviderID(inst); prov != "" {
		q.Set("provider", prov)
	}
	traces, _, ok := fetchNetTracesAPI(ctx, aiHome, runtime, q)
	if ok {
		snap.TraceAvail = true
		snap.Traces = traces
	}
	// 若带 accountRef 查出来较少且该实例绑定了代理端口，再补拉近期代理池记录按端口精确筛选
	if instPort != "" && len(snap.Traces) < 8 {
		q2 := url.Values{}
		q2.Set("limit", "80")
		if allTraces, _, ok2 := fetchNetTracesAPI(ctx, aiHome, runtime, q2); ok2 {
			snap.TraceAvail = true
			seen := make(map[int64]struct{}, len(snap.Traces))
			for _, t := range snap.Traces {
				seen[t.ID] = struct{}{}
			}
			for _, t := range allTraces {
				if _, dup := seen[t.ID]; dup {
					continue
				}
				if proxyPort(t.EgressProxy) == instPort {
					seen[t.ID] = struct{}{}
					snap.Traces = append(snap.Traces, t)
				}
			}
			sort.Slice(snap.Traces, func(i, j int) bool {
				return snap.Traces[i].TimestampMS > snap.Traces[j].TimestampMS
			})
		}
	}

	// 5. 给出 100% 诚实的端到端链路核验结论
	snap.VerdictText, snap.VerdictRGB = computeAppRouteVerdict(inst, snap)
	return snap
}

func computeAppRouteVerdict(inst appsessions.Instance, snap appInspectSnapshot) (string, [3]int) {
	port := proxyPort(inst.ProxyURL)
	switch {
	case inst.Proxied && snap.BypassConns > 0:
		return fmt.Sprintf("⚠ 发现 %d 条直连旁路（已配代理 :%s）", snap.BypassConns, port), ofBad
	case inst.Proxied && snap.ProxiedConns > 0:
		return fmt.Sprintf("✓ 已核验走 AIH 代理 :%s（%d 条活跃 · 0 旁路）", port, snap.ProxiedConns), ofGood
	case inst.Proxied && len(snap.LiveFlows) > 0:
		return fmt.Sprintf("✓ 车道 :%s 活跃转发中（%d 条流 · 0 旁路）", port, len(snap.LiveFlows)), ofGood
	case inst.Proxied && snap.GatewayConns > 0:
		return fmt.Sprintf("◆ 经由 AIH 网关转发（代理 :%s 就绪）", port), ofPink
	case inst.Proxied && inst.ProxyHealth == "down":
		return fmt.Sprintf("✕ 本地代理 :%s 不可达", port), ofBad
	case inst.Proxied:
		return fmt.Sprintf("● AIH 代理 :%s 已就绪（当前空闲待请求）", port), ofGood
	case snap.GatewayConns > 0:
		return fmt.Sprintf("◆ 经由 AIH 本地网关（%d 条活跃连接）", snap.GatewayConns), ofPink
	case snap.SysProxyConns > 0 || snap.TUNConns > 0:
		via := "系统代理"
		if snap.TUNConns > 0 && snap.Host.ExternalTUNOwner != "" {
			via = snap.Host.ExternalTUNOwner + " TUN"
		}
		if snap.SysProxyConns > 0 && snap.TUNConns > 0 {
			via = "系统代理 + " + via
		}
		return fmt.Sprintf("◎ 未绑 AIH 代理 · 实测走 %s（%d 条）", via, snap.SysProxyConns+snap.TUNConns), ofWarn
	case snap.DirectConns > 0:
		return fmt.Sprintf("⇄ 原生本机直连（%d 条外网连接）", snap.DirectConns), ofDim
	default:
		return "⇄ 本机直连模式（当前无外网活跃套接字）", ofDim
	}
}

func inferAppProviderID(inst appsessions.Instance) string {
	low := strings.ToLower(strings.TrimSpace(inst.Name + " " + inst.AppID))
	for _, p := range []string{"codebuddycn", "workbuddycn", "codebuddy", "workbuddy", "opencode", "claude", "codex", "gemini", "qodercn", "qoder", "grok", "zcode", "cline", "agy", "kimi", "kiro"} {
		if strings.Contains(low, p) {
			return p
		}
	}
	return ""
}

func collectProcessTreeInfo(ctx context.Context, rootPIDs []int) ([]appProcNode, []int) {
	if len(rootPIDs) == 0 || goruntime.GOOS == "windows" {
		return nil, nil
	}
	cCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cCtx, "ps", "-eo", "pid=,ppid=,pcpu=,rss=,comm=").Output()
	if err != nil {
		return nil, rootPIDs
	}
	byPID := make(map[int]appProcNode, 256)
	children := make(map[int][]int, 256)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		cpuVal, _ := strconv.ParseFloat(fields[2], 64)
		rssKB, _ := strconv.ParseInt(fields[3], 10, 64)
		comm := filepath.Base(strings.Join(fields[4:], " "))
		byPID[pid] = appProcNode{
			PID:      pid,
			PPID:     ppid,
			Command:  comm,
			CPUPct:   cpuVal,
			RSSBytes: rssKB * 1024,
		}
		children[ppid] = append(children[ppid], pid)
	}

	seen := make(map[int]struct{}, 16)
	queue := append([]int(nil), rootPIDs...)
	var nodes []appProcNode
	var pids []int
	for len(queue) > 0 && len(pids) < 48 {
		cur := queue[0]
		queue = queue[1:]
		if cur <= 0 {
			continue
		}
		if _, dup := seen[cur]; dup {
			continue
		}
		seen[cur] = struct{}{}
		if n, ok := byPID[cur]; ok {
			nodes = append(nodes, n)
			pids = append(pids, cur)
			queue = append(queue, children[cur]...)
		}
	}
	return nodes, pids
}

func collectPIDTreeSockets(
	ctx context.Context,
	pids []int,
	inst appsessions.Instance,
	instPort, mgmtPort, sysProxyPort string,
	pool proxyPoolTelemetry,
	host nettrace.HostNetworkSnapshot,
) ([]procSocketEntry, bool) {
	if len(pids) == 0 {
		return nil, false
	}
	pidStrs := make([]string, 0, len(pids))
	for _, p := range pids {
		pidStrs = append(pidStrs, strconv.Itoa(p))
	}
	cCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cCtx, "lsof", "-nP", "-i", "-a", "-p", strings.Join(pidStrs, ",")).Output()
	if err != nil && len(out) == 0 {
		return nil, false
	}

	var entries []procSocketEntry
	for idx, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || idx == 0 && strings.HasPrefix(line, "COMMAND") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		comm := fields[0]
		pid, _ := strconv.Atoi(fields[1])
		proto := strings.ToUpper(fields[7])
		if proto != "TCP" && proto != "UDP" {
			continue
		}
		// NAME 字段可能包含尾部 "(ESTABLISHED)" / "(LISTEN)"
		namePart := fields[8]
		state := ""
		if len(fields) >= 10 {
			state = strings.Trim(fields[9], "()")
		}
		localAddr, remoteAddr := namePart, ""
		if l, r, ok := strings.Cut(namePart, "->"); ok {
			localAddr, remoteAddr = l, r
		}
		rk, note := classifyProcessSocket(inst, instPort, mgmtPort, sysProxyPort, pool, host, remoteAddr, state)
		entries = append(entries, procSocketEntry{
			PID:       pid,
			Command:   comm,
			Proto:     proto,
			Local:     localAddr,
			Remote:    remoteAddr,
			State:     state,
			RouteKind: rk,
			RouteNote: note,
		})
	}
	// 按关注优先级排序：AIH代理 / 直连旁路 / AIH网关 / 系统代理 / TUN / 外网直连 / 本地IPC / 监听
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].RouteKind != entries[j].RouteKind {
			return entries[i].RouteKind < entries[j].RouteKind
		}
		return entries[i].PID < entries[j].PID
	})
	return entries, true
}

func classifyProcessSocket(
	inst appsessions.Instance,
	instPort, mgmtPort, sysProxyPort string,
	pool proxyPoolTelemetry,
	host nettrace.HostNetworkSnapshot,
	remoteAddr, state string,
) (sockRouteKind, string) {
	if strings.EqualFold(state, "LISTEN") || remoteAddr == "" || remoteAddr == "*:*" {
		return sockRouteListen, "本地监听端口"
	}
	rHost, rPort := splitHostPortLoose(remoteAddr)
	isLoopback := rHost == "127.0.0.1" || rHost == "::1" || rHost == "[::1]" || strings.EqualFold(rHost, "localhost")

	if isLoopback {
		if instPort != "" && rPort == instPort {
			if ln, ok := pool.ByPort[rPort]; ok {
				return sockRouteAIHProxy, fmt.Sprintf("L%d :%s → %s", ln.Index, rPort, nonEmptyOr(ln.NodeLabel, ln.NodeName))
			}
			return sockRouteAIHProxy, "AIH 本地代理 :" + rPort
		}
		if ln, ok := pool.ByPort[rPort]; ok {
			return sockRouteAIHProxy, fmt.Sprintf("L%d :%s → %s", ln.Index, rPort, nonEmptyOr(ln.NodeLabel, ln.NodeName))
		}
		if mgmtPort != "" && rPort == mgmtPort {
			return sockRouteAIHGateway, "AIH 网关 :" + mgmtPort
		}
		if sysProxyPort != "" && rPort == sysProxyPort {
			return sockRouteSysProxy, "系统代理 :" + sysProxyPort
		}
		return sockRouteLocalIPC, "本机进程回环 IPC"
	}

	// 检查是否为 Fake-IP TUN 网段（198.18.0.0/15，如 clash-verge / mihomo TUN）
	if ip := net.ParseIP(strings.Trim(rHost, "[]")); ip != nil {
		if v4 := ip.To4(); v4 != nil && v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			owner := nonEmptyOr(host.ExternalTUNOwner, "外部 TUN")
			return sockRouteExternalTUN, owner + " 接管 (" + rHost + ")"
		}
	}

	if inst.Proxied {
		return sockRouteBypass, "⚠ 绕过代理 :" + instPort + " 直连外网"
	}
	return sockRouteDirect, "原生外网直连"
}

func splitHostPortLoose(addr string) (string, string) {
	if h, p, err := net.SplitHostPort(addr); err == nil {
		return h, p
	}
	if idx := strings.LastIndex(addr, ":"); idx > 0 {
		return addr[:idx], addr[idx+1:]
	}
	return addr, ""
}

// traceMatchesProxyNode 判断一条 network_traffic_traces 记录是否经过了指定代理节点。
func traceMatchesProxyNode(rec nettrace.TraceRecord, node *proxyCenterNode) bool {
	if node == nil {
		return true
	}
	if node.ID != "" && strings.EqualFold(strings.TrimSpace(rec.EgressNodeID), node.ID) {
		return true
	}
	if node.Label != "" && rec.EgressNodeName != "" {
		cleanRec := terminalRegionLabel(rec.EgressNodeName)
		if strings.EqualFold(cleanRec, node.Label) || strings.EqualFold(strings.TrimSpace(rec.EgressNodeName), node.Label) {
			return true
		}
	}
	if p := proxyPort(rec.EgressProxy); p != "" {
		for _, ln := range node.Lanes {
			if ln.Port == p {
				return true
			}
		}
	}
	return false
}

// connMatchesProxyNode 判断一条 mihomo 实时连接是否经过了指定代理节点。
func connMatchesProxyNode(ec enrichedPoolConn, node *proxyCenterNode) bool {
	if node == nil {
		return true
	}
	if node.ID != "" && strings.EqualFold(strings.TrimSpace(ec.Conn.NodeID), node.ID) {
		return true
	}
	if node.Name != "" && strings.EqualFold(strings.TrimSpace(ec.Conn.NodeTag), node.Name) {
		return true
	}
	if node.Label != "" && strings.EqualFold(ec.CleanLabel, node.Label) {
		return true
	}
	return false
}

func isAIHProviderTrace(rec nettrace.TraceRecord) bool {
	if strings.TrimSpace(rec.Provider) != "" || strings.TrimSpace(rec.AccountRef) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(rec.Category)) {
	case nettrace.CategoryRelay, nettrace.CategoryNativeCLI, nettrace.CategoryInternalOAuth, nettrace.CategoryInternalUsage, nettrace.CategoryInternalModels:
		return true
	default:
		return false
	}
}

func formatTraceCategoryLabel(cat string) (string, [3]int) {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case nettrace.CategoryRelay:
		return "AIH 推理", ofPink
	case nettrace.CategoryNativeCLI:
		return "CLI 启动", ofGood
	case nettrace.CategoryInternalOAuth:
		return "OAuth 刷新", ofDeep
	case nettrace.CategoryInternalUsage:
		return "额度轮询", ofDim
	case nettrace.CategoryInternalModels:
		return "模型同步", ofDim
	case nettrace.CategoryInternalProbe:
		return "节点探活", ofDim
	default:
		return "后台请求", ofDim
	}
}

func formatTraceOrigin(rec nettrace.TraceRecord, accountLabels map[string]string) string {
	if acct := strings.TrimSpace(accountLabels[strings.TrimSpace(rec.AccountRef)]); acct != "" {
		return acct
	}
	if p := strings.TrimSpace(rec.Provider); p != "" {
		name := ofBrandOf(p).name
		if ref := strings.TrimSpace(rec.AccountRef); ref != "" {
			return name + " · " + shortSessionID(ref)
		}
		return name
	}
	lbl, _ := formatTraceCategoryLabel(rec.Category)
	return lbl
}

func formatTraceRouteLabel(rec nettrace.TraceRecord) (string, [3]int) {
	mode := strings.ToLower(strings.TrimSpace(rec.EgressMode))
	cleanNode := terminalRegionLabel(rec.EgressNodeName)
	port := proxyPort(rec.EgressProxy)
	switch mode {
	case "pool", "proxy":
		if cleanNode != "" {
			if port != "" {
				return "◎ :" + port + " " + cleanNode, ofGood
			}
			return "◎ " + cleanNode, ofGood
		}
		if port != "" {
			return "◎ 本地代理 :" + port, ofGood
		}
		return "◎ 出口代理池", ofGood
	case "relay":
		return "◆ AIH 中继", ofPink
	case "direct":
		return "⇄ 本机直连", ofDim
	case "unbound":
		return "○ 未绑定出口", ofWarn
	default:
		if cleanNode != "" {
			return "◎ " + cleanNode, ofGood
		}
		return nonEmptyOr(mode, "—"), ofDim
	}
}

func formatTraceStatusBadge(rec nettrace.TraceRecord) (string, [3]int) {
	if rec.ErrorCode != "" {
		return "ERR", ofBad
	}
	if rec.StatusCode == 101 {
		return "WS 101", ofGood
	}
	if rec.StatusCode >= 200 && rec.StatusCode < 300 {
		return fmt.Sprintf("%d OK", rec.StatusCode), ofGood
	}
	if rec.StatusCode >= 300 && rec.StatusCode < 400 {
		return fmt.Sprintf("%d", rec.StatusCode), ofPink
	}
	if rec.StatusCode == 429 {
		return "429 限流", ofWarn
	}
	if rec.StatusCode >= 400 {
		return fmt.Sprintf("%d", rec.StatusCode), ofBad
	}
	if strings.EqualFold(rec.Method, "LAUNCH") {
		return "启动", ofGood
	}
	return "—", ofDim
}

func formatSocketRoutePill(p pickerPalette, sk procSocketEntry) string {
	switch sk.RouteKind {
	case sockRouteAIHProxy:
		return ofPill(p, "✓ AIH代理", ofGood)
	case sockRouteBypass:
		return ofPill(p, "⚠ 直连旁路", ofBad)
	case sockRouteAIHGateway:
		return ofPill(p, "◆ AIH网关", ofPink)
	case sockRouteSysProxy:
		return ofPill(p, "◎ 系统代理", ofWarn)
	case sockRouteExternalTUN:
		return ofPill(p, "◈ 外部TUN", ofDeep)
	case sockRouteDirect:
		return ofDimText(p, "⇄ 本机直连")
	case sockRouteLocalIPC:
		return ofWhisperText(p, "· 本地IPC")
	default:
		return ofWhisperText(p, "◌ 监听")
	}
}

func cleanNodeRegionLabel(raw string) string {
	if lbl := terminalRegionLabel(raw); lbl != "" {
		return lbl
	}
	if cc, name := proxyregion.ParseNodeLabel(raw); cc != "" {
		return "[" + strings.ToUpper(cc) + "] " + name
	}
	return strings.TrimSpace(raw)
}

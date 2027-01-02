package webuiappsapi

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

	"github.com/madou1217/ai_home/internal/runtime/appproxyhealth"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

// DeskInspectPath exposes live process-tree and kernel socket route verification
// for a single app desk instance without leaking credentials or launch secrets.
//
//	GET /v1/management/webui/apps/desk/inspect?id=<instanceId>
const DeskInspectPath = DeskPath + "/inspect"

type inspectProcess struct {
	PID      int     `json:"pid"`
	PPID     int     `json:"ppid"`
	Command  string  `json:"command"`
	CPUPct   float64 `json:"cpuPct"`
	RSSBytes int64   `json:"rssBytes"`
}

type inspectSocket struct {
	PID        int    `json:"pid"`
	Command    string `json:"command"`
	Proto      string `json:"proto"`
	Local      string `json:"local"`
	Remote     string `json:"remote"`
	State      string `json:"state"`
	RouteKind  string `json:"routeKind"`
	RouteLabel string `json:"routeLabel"`
	RouteNote  string `json:"routeNote"`
}

type inspectCounts struct {
	AIHProxy    int `json:"aihProxy"`
	Bypass      int `json:"bypass"`
	AIHGateway  int `json:"aihGateway"`
	SysProxy    int `json:"sysProxy"`
	ExternalTUN int `json:"externalTun"`
	Direct      int `json:"direct"`
	LocalIPC    int `json:"localIpc"`
	Listen      int `json:"listen"`
}

type inspectVerdict struct {
	Code   string `json:"code"`
	Tone   string `json:"tone"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type inspectLaneInfo struct {
	Lane      string `json:"lane,omitempty"`
	Port      int    `json:"port,omitempty"`
	NodeTag   string `json:"nodeTag,omitempty"`
	NodeID    string `json:"nodeId,omitempty"`
	NodeLabel string `json:"nodeLabel,omitempty"`
}

type deskInspectResult struct {
	OK              bool             `json:"ok"`
	SampledAtMS     int64            `json:"sampledAtMs"`
	Instance        deskInstance     `json:"instance"`
	SocketSupported bool             `json:"socketSupported"`
	Processes       []inspectProcess `json:"processes"`
	Sockets         []inspectSocket  `json:"sockets"`
	Counts          inspectCounts    `json:"counts"`
	Verdict         inspectVerdict   `json:"verdict"`
	ProxyLane       *inspectLaneInfo `json:"proxyLane,omitempty"`
}

func (handler *Handler) inspectInstance(response http.ResponseWriter, request *http.Request) {
	id := strings.TrimSpace(request.URL.Query().Get("id"))
	if !validInstanceID(id) {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_payload", "message": "id 无效"})
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 1800*time.Millisecond)
	defer cancel()

	rows, err := handler.snapshot(ctx)
	if err != nil {
		writeSnapshotError(response, request, "inspect_failed", err)
		return
	}
	rows = enrichDeskCLIRoutes(rows, handler.aiHomeDir)

	var found *appsessions.Instance
	for i := range rows {
		if rows[i].ID == id {
			rowCopy := rows[i]
			found = &rowCopy
			break
		}
	}
	if found == nil {
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "instance_not_found", "message": "未找到对应的应用实例"})
		return
	}

	probeCtx, probeCancel := context.WithTimeout(ctx, 180*time.Millisecond)
	enriched := appproxyhealth.Enrich(probeCtx, []appsessions.Instance{*found})
	probeCancel()
	if len(enriched) == 1 {
		*found = enriched[0]
	}

	// Enrich region metadata when missing.
	status := probeDeskProxy(ctx, handler.aiHomeDir).Proxy
	if withRegion := deskRegions(ctx, []appsessions.Instance{*found}, handler.aiHomeDir, status); len(withRegion) == 1 {
		*found = withRegion[0]
	}

	instPort := inspectPortFromURL(found.ProxyURL)
	mgmtPort := inspectPortFromHost(request.Host)
	sysProxyPort := strings.TrimSpace(request.URL.Query().Get("sysProxyPort"))
	lanesByPort := readPoolLanesByPort(ctx, handler.aiHomeDir)

	result := deskInspectResult{
		OK:              true,
		SampledAtMS:     time.Now().UnixMilli(),
		Instance:        deskInstance{Instance: found, Terminal: found.CLITerminal},
		SocketSupported: goruntime.GOOS != "windows",
		Processes:       []inspectProcess{},
		Sockets:         []inspectSocket{},
	}
	if instPort != "" {
		if ln, ok := lanesByPort[instPort]; ok {
			lnCopy := ln
			result.ProxyLane = &lnCopy
		}
	}

	if found.Live && len(found.PIDs) > 0 && goruntime.GOOS != "windows" {
		procs, treePIDs := collectInspectProcessTree(ctx, found.PIDs)
		result.Processes = procs
		if len(treePIDs) > 0 {
			sockets := collectInspectSockets(ctx, treePIDs, *found, instPort, mgmtPort, sysProxyPort, lanesByPort)
			result.Sockets = sockets
			for _, sk := range sockets {
				switch sk.RouteKind {
				case "aih_proxy":
					result.Counts.AIHProxy++
				case "bypass":
					result.Counts.Bypass++
				case "aih_gateway":
					result.Counts.AIHGateway++
				case "sys_proxy":
					result.Counts.SysProxy++
				case "external_tun":
					result.Counts.ExternalTUN++
				case "direct":
					result.Counts.Direct++
				case "local_ipc":
					result.Counts.LocalIPC++
				case "listen":
					result.Counts.Listen++
				}
			}
		}
	}

	result.Verdict = computeInspectVerdict(*found, instPort, result)
	writeJSON(response, http.StatusOK, result)
}

func computeInspectVerdict(inst appsessions.Instance, instPort string, res deskInspectResult) inspectVerdict {
	if !inst.Live {
		return inspectVerdict{
			Code:   "exited",
			Tone:   "neutral",
			Title:  "实例已退出（仅保留历史路由快照）",
			Detail: "进程已结束，以下展示启动时登记的代理配置与历史 AIH 追踪账本。",
		}
	}
	c := res.Counts
	switch {
	case inst.Proxied && c.Bypass > 0:
		return inspectVerdict{
			Code:   "bypass_detected",
			Tone:   "danger",
			Title:  fmt.Sprintf("发现 %d 条直连旁路（已配代理 :%s）", c.Bypass, instPort),
			Detail: "检测到进程树存在绕过本地代理端口的外网直连套接字；若应用忽略环境变量，请改用浏览器参数或严格隔离模式。",
		}
	case inst.Proxied && c.AIHProxy > 0:
		return inspectVerdict{
			Code:   "verified_proxy",
			Tone:   "success",
			Title:  fmt.Sprintf("已核验走 AIH 代理 :%s（%d 条活跃 · 0 旁路）", instPort, c.AIHProxy),
			Detail: "进程树内活跃外网连接均经由本地 AIH 代理端口转发，未观测到外网直连旁路。",
		}
	case inst.Proxied && c.AIHGateway > 0:
		return inspectVerdict{
			Code:   "gateway_active",
			Tone:   "info",
			Title:  fmt.Sprintf("经由 AIH 本地网关转发（代理 :%s 就绪）", instPort),
			Detail: "进程正在连接 AIH 本地服务网关（Relay 中转），出口代理通道处于就绪状态。",
		}
	case inst.Proxied && inst.ProxyHealth == "down":
		return inspectVerdict{
			Code:   "proxy_down",
			Tone:   "danger",
			Title:  fmt.Sprintf("本地代理端口 :%s 不可达", instPort),
			Detail: "该实例绑定的代理端口当前未响应探活，请尝试在应用看台执行续约重连。",
		}
	case inst.Proxied:
		if !res.SocketSupported {
			return inspectVerdict{
				Code:   "proxy_configured",
				Tone:   "info",
				Title:  fmt.Sprintf("已绑定 AIH 代理 :%s（请结合下方代理实时流核验）", instPort),
				Detail: "当前宿主平台不支持 lsof 内核套接字采样，可直接通过代理实时流与 AIH 追踪账本核对转发链路。",
			}
		}
		return inspectVerdict{
			Code:   "proxy_idle",
			Tone:   "success",
			Title:  fmt.Sprintf("AIH 代理 :%s 已就绪（当前空闲待请求 · 0 旁路）", instPort),
			Detail: "代理端口探活正常，进程当前无外网活跃套接字；发起请求后将实时显示连接核验。",
		}
	case c.AIHGateway > 0:
		return inspectVerdict{
			Code:   "gateway_only",
			Tone:   "info",
			Title:  fmt.Sprintf("经由 AIH 本地网关中转（%d 条活跃连接）", c.AIHGateway),
			Detail: "该实例通过 AIH 本地网关进行请求转发，具体出口线路可在「AIH Provider 追踪」中核对。",
		}
	case c.SysProxy > 0 || c.ExternalTUN > 0:
		via := "系统代理"
		if c.ExternalTUN > 0 && c.SysProxy == 0 {
			via = "外部 TUN"
		} else if c.ExternalTUN > 0 && c.SysProxy > 0 {
			via = "系统代理 + 外部 TUN"
		}
		return inspectVerdict{
			Code:   "external_proxy",
			Tone:   "warning",
			Title:  fmt.Sprintf("未绑 AIH 代理 · 实测走 %s（%d 条连接）", via, c.SysProxy+c.ExternalTUN),
			Detail: "该实例未单独绑定 AIH 代理端口，内核套接字显示其正经由宿主机网络环境转发。",
		}
	case c.Direct > 0:
		return inspectVerdict{
			Code:   "direct_active",
			Tone:   "neutral",
			Title:  fmt.Sprintf("原生本机直连（%d 条外网连接）", c.Direct),
			Detail: "该实例以直连方式运行，外网套接字直接连接远端主机。",
		}
	default:
		return inspectVerdict{
			Code:   "direct_idle",
			Tone:   "neutral",
			Title:  "本机直连模式（当前无外网活跃套接字）",
			Detail: "未绑定 AIH 独立代理端口，当前进程树无活跃外网连接。",
		}
	}
}

func readPoolLanesByPort(ctx context.Context, aiHomeDir string) map[string]inspectLaneInfo {
	out := make(map[string]inspectLaneInfo)
	if strings.TrimSpace(aiHomeDir) == "" {
		return out
	}
	dir := filepath.Join(aiHomeDir, "run", "egress-pool")
	var st struct {
		ControllerPort int               `json:"controllerPort"`
		Secret         string            `json:"secret"`
		NodeIDs        map[string]string `json:"nodeIds"`
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	var doc struct {
		Inbounds []struct {
			Tag        string `json:"tag"`
			ListenPort int    `json:"listen_port"`
		} `json:"inbounds"`
	}
	rawSB, err := os.ReadFile(filepath.Join(dir, "sing-box.json"))
	if err != nil || json.Unmarshal(rawSB, &doc) != nil {
		return out
	}

	// Optional fast lookup of live lane -> active node tag from controller /proxies (bounded 250ms).
	laneToNodeTag := make(map[string]string)
	if st.ControllerPort > 0 {
		pCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		req, reqErr := http.NewRequestWithContext(pCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/proxies", st.ControllerPort), nil)
		if reqErr == nil {
			if st.Secret != "" {
				req.Header.Set("Authorization", "Bearer "+st.Secret)
			}
			client := &http.Client{Timeout: 250 * time.Millisecond, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
			if resp, doErr := client.Do(req); doErr == nil {
				var body struct {
					Proxies map[string]struct {
						Now string `json:"now"`
					} `json:"proxies"`
				}
				if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&body) == nil {
					for name, p := range body.Proxies {
						if strings.HasPrefix(strings.ToUpper(name), "LANE-") && p.Now != "" {
							laneToNodeTag[strings.ToUpper(name)] = p.Now
						}
					}
				}
				_ = resp.Body.Close()
			}
		}
	}

	for _, inb := range doc.Inbounds {
		if !strings.HasPrefix(inb.Tag, "aih-lane-") || inb.ListenPort <= 0 {
			continue
		}
		laneName := "LANE-" + strings.TrimPrefix(inb.Tag, "aih-lane-")
		nodeTag := laneToNodeTag[laneName]
		out[strconv.Itoa(inb.ListenPort)] = inspectLaneInfo{
			Lane:    laneName,
			Port:    inb.ListenPort,
			NodeTag: nodeTag,
			NodeID:  st.NodeIDs[nodeTag],
		}
	}
	return out
}

func collectInspectProcessTree(ctx context.Context, rootPIDs []int) ([]inspectProcess, []int) {
	if len(rootPIDs) == 0 || goruntime.GOOS == "windows" {
		return []inspectProcess{}, nil
	}
	cCtx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cCtx, "ps", "-eo", "pid=,ppid=,pcpu=,rss=,comm=").Output()
	if err != nil {
		return []inspectProcess{}, rootPIDs
	}
	byPID := make(map[int]inspectProcess, 256)
	children := make(map[int][]int, 256)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 5 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		ppid, e2 := strconv.Atoi(fields[1])
		if e1 != nil || e2 != nil || pid <= 0 {
			continue
		}
		cpuVal, _ := strconv.ParseFloat(fields[2], 64)
		rssKB, _ := strconv.ParseInt(fields[3], 10, 64)
		comm := filepath.Base(strings.Join(fields[4:], " "))
		byPID[pid] = inspectProcess{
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
	procs := make([]inspectProcess, 0, len(rootPIDs))
	pids := make([]int, 0, len(rootPIDs))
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
			procs = append(procs, n)
			pids = append(pids, cur)
			queue = append(queue, children[cur]...)
		}
	}
	return procs, pids
}

var inspectRoutePriority = map[string]int{
	"aih_proxy":    0,
	"bypass":       1,
	"aih_gateway":  2,
	"sys_proxy":    3,
	"external_tun": 4,
	"direct":       5,
	"local_ipc":    6,
	"listen":       7,
}

func collectInspectSockets(
	ctx context.Context,
	pids []int,
	inst appsessions.Instance,
	instPort, mgmtPort, sysProxyPort string,
	lanesByPort map[string]inspectLaneInfo,
) []inspectSocket {
	if len(pids) == 0 {
		return []inspectSocket{}
	}
	pidStrs := make([]string, 0, len(pids))
	for _, p := range pids {
		pidStrs = append(pidStrs, strconv.Itoa(p))
	}
	cCtx, cancel := context.WithTimeout(ctx, 850*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cCtx, "lsof", "-nP", "-i", "-a", "-p", strings.Join(pidStrs, ",")).Output()
	if err != nil && len(out) == 0 {
		return []inspectSocket{}
	}

	entries := make([]inspectSocket, 0, 16)
	for idx, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (idx == 0 && strings.HasPrefix(line, "COMMAND")) {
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
		namePart := fields[8]
		state := ""
		if len(fields) >= 10 {
			state = strings.Trim(fields[9], "()")
		}
		localAddr, remoteAddr := namePart, ""
		if l, r, ok := strings.Cut(namePart, "->"); ok {
			localAddr, remoteAddr = l, r
		}
		kind, label, note := classifyInspectSocket(inst, instPort, mgmtPort, sysProxyPort, lanesByPort, remoteAddr, state)
		entries = append(entries, inspectSocket{
			PID:        pid,
			Command:    comm,
			Proto:      proto,
			Local:      localAddr,
			Remote:     remoteAddr,
			State:      state,
			RouteKind:  kind,
			RouteLabel: label,
			RouteNote:  note,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		pi, pj := inspectRoutePriority[entries[i].RouteKind], inspectRoutePriority[entries[j].RouteKind]
		if pi != pj {
			return pi < pj
		}
		return entries[i].PID < entries[j].PID
	})
	return entries
}

func classifyInspectSocket(
	inst appsessions.Instance,
	instPort, mgmtPort, sysProxyPort string,
	lanesByPort map[string]inspectLaneInfo,
	remoteAddr, state string,
) (kind, label, note string) {
	if strings.EqualFold(state, "LISTEN") || remoteAddr == "" || remoteAddr == "*:*" {
		return "listen", "本地监听", "本地监听端口"
	}
	rHost, rPort := splitInspectHostPort(remoteAddr)
	isLoopback := rHost == "127.0.0.1" || rHost == "::1" || rHost == "[::1]" || strings.EqualFold(rHost, "localhost")
	if isLoopback {
		if instPort != "" && rPort == instPort {
			if ln, ok := lanesByPort[rPort]; ok {
				return "aih_proxy", "AIH 代理", fmt.Sprintf("%s :%s", ln.Lane, rPort)
			}
			return "aih_proxy", "AIH 代理", "AIH 本地代理 :" + rPort
		}
		if ln, ok := lanesByPort[rPort]; ok {
			return "aih_proxy", "AIH 代理", fmt.Sprintf("%s :%s", ln.Lane, rPort)
		}
		if mgmtPort != "" && rPort == mgmtPort {
			return "aih_gateway", "AIH 网关", "AIH 本地网关 :" + mgmtPort
		}
		if sysProxyPort != "" && rPort == sysProxyPort {
			return "sys_proxy", "系统代理", "宿主机系统代理 :" + sysProxyPort
		}
		return "local_ipc", "本地 IPC", "本机回环通信"
	}

	// Fake-IP TUN range (198.18.0.0/15, e.g., Clash / Mihomo / Sing-box system TUN).
	if ip := net.ParseIP(strings.Trim(rHost, "[]")); ip != nil {
		if v4 := ip.To4(); v4 != nil && v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return "external_tun", "外部 TUN", "Fake-IP TUN 接管 (" + rHost + ")"
		}
	}

	if inst.Proxied {
		return "bypass", "直连旁路", "绕过代理 :" + instPort + " 直连外网"
	}
	return "direct", "外网直连", "原生外网直连"
}

func inspectPortFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u != nil && u.Port() != "" {
		return u.Port()
	}
	_, port := splitInspectHostPort(trimmed)
	return port
}

func inspectPortFromHost(host string) string {
	_, port := splitInspectHostPort(strings.TrimSpace(host))
	if port != "" {
		return port
	}
	return "9527"
}

func splitInspectHostPort(addr string) (string, string) {
	if h, p, err := net.SplitHostPort(addr); err == nil {
		return h, p
	}
	if idx := strings.LastIndex(addr, ":"); idx > 0 {
		return addr[:idx], addr[idx+1:]
	}
	return addr, ""
}

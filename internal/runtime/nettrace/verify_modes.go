package nettrace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
)

// VerifyEgressModes runs a non-destructive live check across all 5 account egress
// modes using ephemeral loopback mock servers plus read-only host probes.
// It never mutates any account binding or interrupts running CLI sessions.
func VerifyEgressModes(ctx context.Context, aiHomeDir string, enricher EgressEnricher) VerifyModesResult {
	res := VerifyModesResult{
		OK:          true,
		CheckedAtMS: time.Now().UnixMilli(),
		Modes:       make([]VerifyModeEntry, 0, 5),
	}

	// Spin up ephemeral loopback mock target and mock HTTP proxy (auto-closed).
	mockTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"peer":      r.RemoteAddr,
			"mockProxy": r.Header.Get("X-Mock-Proxy"),
			"path":      r.URL.Path,
		})
	}))
	defer mockTarget.Close()

	mockProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetURL := r.URL.String()
		if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
			http.Error(w, "bad proxy target", http.StatusBadRequest)
			return
		}
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		outReq.Header = r.Header.Clone()
		outReq.Header.Set("X-Mock-Proxy", "hit")
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
		resp, err := client.Do(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer mockProxy.Close()

	res.Modes = append(res.Modes, verifyPoolMode(ctx, aiHomeDir, enricher))
	res.Modes = append(res.Modes, verifyURLMockMode(ctx, mockProxy.URL, mockTarget.URL))
	res.Modes = append(res.Modes, verifySystemProxyMode(ctx))
	tunEntry, tunActive, tunOwner := verifyTUNMode(ctx)
	res.Modes = append(res.Modes, tunEntry)
	res.Modes = append(res.Modes, verifyDirectMode(ctx, mockTarget.URL, tunActive, tunOwner))
	return res
}

func verifyPoolMode(ctx context.Context, aiHomeDir string, enricher EgressEnricher) VerifyModeEntry {
	entry := VerifyModeEntry{
		Mode:  "pool",
		Label: "AIH 出口池",
	}
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(aiHomeDir), "run", "egress-pool", "state.json"))
	if err != nil {
		entry.Status = "unavailable"
		entry.Detail = "出口池未运行（未找到 run/egress-pool/state.json）"
		return entry
	}
	var st poolStateLite
	if json.Unmarshal(raw, &st) != nil || len(st.Lanes) == 0 {
		entry.Status = "unavailable"
		entry.Detail = "出口池无活跃账号车道"
		return entry
	}
	var pickedAcct, pickedURL string
	for acct, laneURL := range st.Lanes {
		if strings.TrimSpace(laneURL) != "" {
			pickedAcct, pickedURL = acct, strings.TrimSpace(laneURL)
			break
		}
	}
	if pickedURL == "" {
		entry.Status = "unavailable"
		entry.Detail = "出口池没有可用车道地址"
		return entry
	}
	entry.ProxyUsed = pickedURL
	if enricher != nil {
		info := enricher.EnrichAccountEgress(pickedAcct, pickedURL)
		entry.Route = info.NodeLabel
		entry.ExitIP = info.ExitIP
		entry.Region = info.Region
	}
	parsed, err := url.Parse(pickedURL)
	if err != nil {
		entry.Status = "error"
		entry.Detail = "车道地址无效: " + err.Error()
		return entry
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := &http.Client{
		Timeout:   8 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(parsed)},
	}
	start := time.Now()
	req, _ := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://ip-api.com/json/?fields=status,countryCode,city,query", nil)
	resp, err := client.Do(req)
	dur := time.Since(start)
	entry.LatencyMS = dur.Milliseconds()
	if err != nil {
		entry.Status = "error"
		entry.Detail = fmt.Sprintf("经车道 %s (%s) 探测失败: %v", pickedURL, entry.Route, err)
		return entry
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	entry.SpeedBps = bytesPerSecond(int64(len(body)), max(int64(1), dur.Milliseconds()))
	var geo struct {
		CountryCode string `json:"countryCode"`
		City        string `json:"city"`
		Query       string `json:"query"`
	}
	if json.Unmarshal(body, &geo) == nil && geo.Query != "" {
		entry.ExitIP = geo.Query
		if geo.CountryCode != "" {
			entry.Region = strings.TrimSpace(geo.CountryCode + " " + geo.City)
		}
	}
	entry.Status = "ok"
	entry.Detail = fmt.Sprintf("已真实通过车道 %s 访问上游（%s），未回落直连", pickedURL, entry.ExitIP)
	return entry
}

func verifyURLMockMode(ctx context.Context, proxyURL, targetURL string) VerifyModeEntry {
	entry := VerifyModeEntry{
		Mode:      "url",
		Label:     "外部代理地址 (Mock 验证)",
		ProxyUsed: proxyURL,
		Route:     "Client → Mock HTTP Proxy → Mock Target",
	}
	parsed, _ := url.Parse(proxyURL)
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(parsed)},
	}
	start := time.Now()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, targetURL+"/verify-url", nil)
	resp, err := client.Do(req)
	dur := time.Since(start)
	entry.LatencyMS = dur.Milliseconds()
	if err != nil {
		entry.Status = "error"
		entry.Detail = "Mock 代理转发失败: " + err.Error()
		return entry
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	entry.SpeedBps = bytesPerSecond(int64(len(body)), max(int64(1), dur.Milliseconds()))
	var payload struct {
		MockProxy string `json:"mockProxy"`
		Peer      string `json:"peer"`
	}
	_ = json.Unmarshal(body, &payload)
	if payload.MockProxy != "hit" {
		entry.Status = "error"
		entry.Detail = "目标未收到 Mock 代理注入头，疑似绕过代理"
		return entry
	}
	entry.Status = "ok"
	entry.Detail = "目标实收 X-Mock-Proxy: hit，确认 100% 经由指定代理转发"
	return entry
}

func verifySystemProxyMode(ctx context.Context) VerifyModeEntry {
	entry := VerifyModeEntry{
		Mode:  "system",
		Label: "现有系统代理 (只读复用)",
	}
	if runtime.GOOS != "darwin" {
		entry.Status = "unavailable"
		entry.Detail = "当前仅在 macOS 执行实时 scutil/networksetup 探测"
		return entry
	}
	st, err := agyegress.DetectSystemProxy(ctx)
	if err != nil {
		entry.Status = "error"
		entry.Detail = "系统代理探测失败: " + err.Error()
		return entry
	}
	if !st.Enabled {
		entry.Status = "fail_closed"
		entry.Route = st.Source
		entry.Detail = "当前系统代理未启用（已忽略未连接网卡残留配置）：绑定此模式的账号会按 fail-closed 拒绝出网，不会回落直连"
		return entry
	}
	proxyURL := st.HTTPSProxy
	if proxyURL == "" {
		proxyURL = st.HTTPProxy
	}
	if proxyURL == "" {
		proxyURL = st.SOCKSProxy
	}
	entry.ProxyUsed = RedactProxyURL(proxyURL)
	entry.Route = st.Source
	if parsed, parseErr := url.Parse(proxyURL); parseErr == nil && parsed.Host != "" {
		start := time.Now()
		conn, dialErr := net.DialTimeout("tcp", parsed.Host, 1500*time.Millisecond)
		entry.LatencyMS = time.Since(start).Milliseconds()
		if dialErr != nil {
			entry.Status = "error"
			entry.Detail = fmt.Sprintf("探测到系统代理 %s（来源 %s），但端口当前不可达 (%v)", entry.ProxyUsed, st.Source, dialErr)
			return entry
		}
		_ = conn.Close()
		entry.Status = "ok"
		entry.Detail = fmt.Sprintf("检测到系统代理已启用且端口可达：%s (%d ms)", entry.ProxyUsed, entry.LatencyMS)
		return entry
	}
	entry.Status = "ok"
	entry.Detail = fmt.Sprintf("检测到系统代理已启用：%s", entry.ProxyUsed)
	return entry
}

func verifyTUNMode(ctx context.Context) (VerifyModeEntry, bool, string) {
	entry := VerifyModeEntry{
		Mode:  "tun",
		Label: "现有外部 TUN (只读复用)",
	}
	if runtime.GOOS != "darwin" {
		entry.Status = "unavailable"
		entry.Detail = "当前仅在 macOS 执行实时 TUN/fake-IP 探测"
		return entry, false, ""
	}
	st, err := agyegress.DetectTUN(ctx)
	if err != nil {
		entry.Status = "error"
		entry.Detail = "TUN 探测失败: " + err.Error()
		return entry, false, ""
	}
	if st.State != "active" {
		entry.Status = "fail_closed"
		entry.Detail = fmt.Sprintf("当前未检测到外部 TUN（状态=%s）：绑定此模式的账号会 fail-closed 拒绝出网", st.State)
		return entry, false, ""
	}
	owner := st.Owner
	if owner == "" {
		owner = "external"
	}
	entry.Route = "外部 TUN (" + owner + ")"
	start := time.Now()
	client := &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{Proxy: nil}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://ip-api.com/json/?fields=status,countryCode,city,isp,query", nil)
	resp, err := client.Do(req)
	dur := time.Since(start)
	entry.LatencyMS = dur.Milliseconds()
	if err == nil {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		entry.SpeedBps = bytesPerSecond(int64(len(body)), max(int64(1), dur.Milliseconds()))
		var geo struct {
			CountryCode string `json:"countryCode"`
			City        string `json:"city"`
			ISP         string `json:"isp"`
			Query       string `json:"query"`
		}
		if json.Unmarshal(body, &geo) == nil && geo.Query != "" {
			entry.ExitIP = geo.Query
			entry.Region = strings.TrimSpace(geo.CountryCode + " " + geo.City)
			entry.Detail = fmt.Sprintf("已识别外部 TUN（%s），域名流量实测出口 %s (%s)", owner, geo.Query, geo.ISP)
		}
	}
	if entry.Detail == "" {
		entry.Detail = fmt.Sprintf("已识别外部 TUN（%s）活跃（含 RFC 2544 198.18.0.0/15 fake-IP 接管）", owner)
	}
	entry.Status = "ok"
	return entry, true, owner
}

func verifyDirectMode(ctx context.Context, targetURL string, tunActive bool, tunOwner string) VerifyModeEntry {
	entry := VerifyModeEntry{
		Mode:  "direct",
		Label: "直连 (不注入账号代理)",
		Route: "Client (Proxy=nil) → 目标（对比失效代理隔离）",
	}
	// Verify without mutating process-wide env: a client configured with a dead
	// proxy must fail closed, while explicit Proxy=nil reaches the mock target.
	deadProxy, _ := url.Parse("http://127.0.0.1:1")
	poisonedClient := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(deadProxy)},
	}
	poisonReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, targetURL+"/verify-poisoned", nil)
	if poisonResp, poisonErr := poisonedClient.Do(poisonReq); poisonErr == nil {
		_ = poisonResp.Body.Close()
		entry.Status = "error"
		entry.Detail = "对照组失效代理意外连通目标"
		return entry
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	start := time.Now()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, targetURL+"/verify-direct", nil)
	resp, err := client.Do(req)
	dur := time.Since(start)
	entry.LatencyMS = dur.Milliseconds()
	if err != nil {
		entry.Status = "error"
		entry.Detail = "直连验证失败: " + err.Error()
		return entry
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	entry.SpeedBps = bytesPerSecond(int64(len(body)), max(int64(1), dur.Milliseconds()))
	var payload struct {
		MockProxy string `json:"mockProxy"`
	}
	_ = json.Unmarshal(body, &payload)
	if payload.MockProxy != "" {
		entry.Status = "error"
		entry.Detail = "直连意外经过了代理"
		return entry
	}
	entry.Status = "ok"
	entry.Detail = "对照组失效代理 127.0.0.1:1 已 fail-closed 失败；显式直连 (Proxy=nil) 直达 Mock 目标"
	if envPx := strings.TrimSpace(os.Getenv("HTTP_PROXY")); envPx != "" {
		entry.Detail += "（当前进程含 HTTP_PROXY 环境变量，显式 direct 已绕过）"
	}
	if tunActive {
		entry.Caveat = fmt.Sprintf("宿主机存在活跃外部 TUN（%s）：应用层虽不注入代理，但公网域名仍可能被系统路由进该隧道", tunOwner)
	}
	return entry
}

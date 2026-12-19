package egress

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	// DefaultProxyProbeURL 是出口连通性探测的中性 204 地址（与 Node DEFAULT_PROXY_PROBE_URL 一致）。
	DefaultProxyProbeURL = "https://www.gstatic.com/generate_204"
	// ProbeGroupName 是 mihomo 配置中共享探测入站的组名。
	ProbeGroupName = "AIH-PROBE"
	// DefaultProbeTimeoutMS 是中性节点延迟探测的基础超时。
	DefaultProbeTimeoutMS = 5000
	// DefaultUpstreamProbeTimeoutMS 是经节点请求上游探测的超时。
	DefaultUpstreamProbeTimeoutMS = 10000
	// DefaultProbeConcurrency 是全量探测时的并发数。
	DefaultProbeConcurrency = 8
)

// UpstreamProbeResult 描述单节点探测上游的结果。
type UpstreamProbeResult struct {
	Status  string       `json:"status"`
	Reason  string       `json:"reason"`
	Node    string       `json:"node"`
	ExitKey string       `json:"exitKey,omitempty"`
	Geo     *GeoLocation `json:"geo,omitempty"`
}

// NodeProbeOutcome 描述单节点中性延迟探测结果。
type NodeProbeOutcome struct {
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latencyMs,omitempty"`
	Error     string `json:"error,omitempty"`
	// HandshakeMS 是到节点入口的 TCP 握手耗时，端到端延迟包含它。
	HandshakeMS int64 `json:"handshakeMs,omitempty"`
}

// ProbeURLFor 返回上游被动探测使用的无凭据端点 URL（<origin>/v1/models）。
func ProbeURLFor(upstream *UpstreamInfo) string {
	if upstream == nil {
		return ""
	}
	base := strings.TrimSpace(upstream.BaseURL)
	if base == "" && strings.TrimSpace(upstream.Host) != "" {
		base = "https://" + strings.TrimSpace(upstream.Host)
	}
	base = strings.TrimRight(base, "/")
	if base == "" {
		return ""
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return fmt.Sprintf("%s://%s/v1/models", parsed.Scheme, parsed.Host)
}

func (m *Manager) withProbeNode(ctx context.Context, nodeName string, fn func(client *http.Client) error) error {
	m.probeMu.Lock()
	defer m.probeMu.Unlock()

	target := strings.TrimSpace(nodeName)
	if target == "" {
		return fmt.Errorf("egress_pool_node_unknown")
	}
	batch, err := m.prepareProbes(ctx, target, 0)
	if err != nil || batch.source.cfg.ProbePort <= 0 {
		return fmt.Errorf("egress_pool_probe_unavailable")
	}
	ctrl, probePort, entry := batch.ctrl, batch.source.cfg.ProbePort, batch.entries[0]
	if err := ctrl.SelectProxy(ctx, ProbeGroupName, entry.Name); err != nil {
		return fmt.Errorf("egress_pool_probe_select_failed")
	}
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", probePort)
	client, err := NewDirectOrProxiedHTTPClient(proxyURL, m.upstreamProbeTimeout)
	if err != nil {
		return fmt.Errorf("probe_client_failed")
	}
	if err := fn(client); err != nil {
		return err
	}
	if m.checkSelectionSource(&batch.source) != nil {
		return fmt.Errorf("egress_pool_probe_unavailable")
	}
	return nil
}

func (m *Manager) fetchUpstreamViaNode(ctx context.Context, nodeName string, targetURL string) (reached bool, statusCode int, bodyText string, fetchErr string) {
	err := m.withProbeNode(ctx, nodeName, func(client *http.Client) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			fetchErr = "probe_url_invalid"
			return nil
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Connection", "close")
		req.Close = true
		resp, err := client.Do(req)
		if err != nil {
			fetchErr = classifyProbeNetError(err)
			return nil
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4000))
		reached = true
		statusCode = resp.StatusCode
		bodyText = string(raw)
		return nil
	})
	if err != nil {
		return false, 0, "", err.Error()
	}
	return reached, statusCode, bodyText, fetchErr
}

func classifyProbeNetError(err error) string {
	if err == nil {
		return "error"
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline"):
		return "TimeoutError"
	case strings.Contains(lower, "econnreset") || strings.Contains(lower, "connection reset"):
		return "ECONNRESET"
	case strings.Contains(lower, "econnrefused") || strings.Contains(lower, "connection refused"):
		return "ECONNREFUSED"
	case strings.Contains(lower, "eof"):
		return "EOF"
	default:
		return "error"
	}
}

// LookupNodeGeo 经指定节点查出口 IP 并结合本地 GeoIP 数据库定位，写入节点账本。
func (m *Manager) LookupNodeGeo(ctx context.Context, name string, force bool) (*GeoLocation, error) {
	nodeName := strings.TrimSpace(name)
	if err := m.syncHealthBindingsLocked(); err != nil {
		return nil, err
	}
	entry, found := m.health.NodeInfo(nodeName)
	if !found {
		return nil, fmt.Errorf("egress_pool_node_unknown")
	}
	if !force {
		if cached := m.health.GeoOf(nodeName); cached != nil && cached.At+m.nodeGeoTTLMS > m.nowMS() {
			return cached, nil
		}
	}
	var geo GeoLocation
	var lookupErr error
	err := m.withProbeNode(ctx, entry.NodeID, func(client *http.Client) error {
		g, gErr := LookupIPGeoWithFallback(ctx, m.aiHomeDir, m.homeDir, "", client, m.nowMS())
		if gErr != nil {
			lookupErr = gErr
			return nil
		}
		geo = g
		return nil
	})
	if err != nil {
		return nil, err
	}
	if lookupErr != nil {
		return nil, lookupErr
	}
	if !m.health.recordGeo(nodeName, &entry, geo) {
		return nil, fmt.Errorf("egress_pool_geo_not_current")
	}
	return &geo, nil
}

// ProbeUpstreamViaNode 对单个节点执行「中性延迟探测 → 无凭据上游探测 → 实测入账」。
//
// 探测窗口内出口池换代（重建内核 / 重载配置）时，旧结果不能记到新路线上；
// 这里对新绑定重做一次，而不是把并发保护当成用户可见的失败。
func (m *Manager) ProbeUpstreamViaNode(ctx context.Context, upstream *UpstreamInfo, nodeName string) UpstreamProbeResult {
	target := strings.TrimSpace(nodeName)
	if upstream == nil || target == "" {
		return UpstreamProbeResult{Status: "skipped", Reason: "probe_context_missing", Node: target}
	}
	probeURL := ProbeURLFor(upstream)
	if probeURL == "" {
		return UpstreamProbeResult{Status: "skipped", Reason: "probe_url_invalid", Node: target}
	}
	result, retry := m.probeUpstreamViaNodeOnce(ctx, upstream, target, probeURL)
	for attempt := 0; retry && attempt < probeGenerationRetries && ctx.Err() == nil; attempt++ {
		result, retry = m.probeUpstreamViaNodeOnce(ctx, upstream, target, probeURL)
	}
	return result
}

// probeUpstreamViaNodeOnce 执行一次完整探测；retry 表示结果因换代作废、可重做。
func (m *Manager) probeUpstreamViaNodeOnce(
	ctx context.Context,
	upstream *UpstreamInfo,
	target string,
	probeURL string,
) (UpstreamProbeResult, bool) {
	entry, found := m.health.NodeInfo(target)
	if !found {
		return UpstreamProbeResult{Status: "skipped", Reason: "egress_pool_node_unknown", Node: target}, false
	}
	neutral := m.ProbeNode(ctx, entry.NodeID)
	if !neutral.OK {
		if neutral.Error == errPoolGenerationChanged.Error() {
			return UpstreamProbeResult{Status: "skipped", Reason: errPoolGenerationChanged.Error(), Node: target}, true
		}
		return UpstreamProbeResult{Status: "skipped", Reason: "node_unreachable", Node: target}, false
	}

	reached, statusCode, bodyText, netErr := m.fetchUpstreamViaNode(ctx, entry.NodeID, probeURL)
	if !reached && (netErr == "egress_pool_probe_unavailable" || netErr == "egress_pool_node_unknown" || netErr == "egress_pool_probe_select_failed" || netErr == "probe_client_failed") {
		return UpstreamProbeResult{Status: "skipped", Reason: netErr, Node: target}, false
	}

	status := "reachable"
	reason := fmt.Sprintf("http_%d", statusCode)
	if !reached {
		status = "blocked"
		reason = "upstream_unreachable:" + netErr
	} else if sig := IsRegionDenied(upstream, statusCode, bodyText); sig != "" {
		status = "blocked"
		reason = "region_denied:" + sig
	}

	latest, ok := m.health.NodeInfo(entry.NodeID)
	switch {
	case ctx.Err() != nil:
		// 客户端超时/断开不是池换代；归错因会把一次超时伪装成并发冲突。
		return UpstreamProbeResult{Status: "skipped", Reason: "probe_cancelled", Node: target}, false
	case !ok:
		return UpstreamProbeResult{Status: "skipped", Reason: "egress_pool_node_unknown", Node: target}, false
	case !entry.sameRoute(latest):
		return UpstreamProbeResult{Status: "skipped", Reason: errPoolGenerationChanged.Error(), Node: target}, true
	}
	exitKey := NodeExitKey(entry.NodeID)
	if exitKey != "" && m.aiHomeDir != "" {
		if !RecordUpstreamEvidence(ctx, m.aiHomeDir, upstream.ID, exitKey, UpstreamEvidenceEntry{
			Status: status, Reason: reason, Source: "probe", NodeID: entry.NodeID,
			UpstreamID: upstream.ID, Endpoint: entry.Identity,
		}, m.nowMS()) {
			return UpstreamProbeResult{Status: "skipped", Reason: "egress_pool_evidence_write_failed", Node: target}, false
		}
	}
	return UpstreamProbeResult{
		Status:  status,
		Reason:  reason,
		Node:    target,
		ExitKey: exitKey,
	}, false
}

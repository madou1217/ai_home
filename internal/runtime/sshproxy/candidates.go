package sshproxy

import (
	"context"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/platform"
	"github.com/madou1217/ai_home/internal/runtime/proxypoollease"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

func (m *LeaseManager) Candidates() []Candidate {
	return m.CandidatesContext(context.Background())
}

func (m *LeaseManager) CandidatesContext(ctx context.Context) []Candidate {
	items, _ := m.candidateSnapshot(ctx)
	return items
}

// Use the source ID for selection, geo, scoring and feedback. The legacy
// endpoint is a deny-list alias only; it never joins two source nodes.
func disabled(policy egress.NodePolicy, node egress.ProxyNode) bool {
	if len(policy.Disabled) == 0 {
		return false
	}
	for _, key := range []string{
		node.ID, egress.NodeExitIdentity(node),
		egress.BuildExitIdentity(node.Protocol, node.Server, node.Port),
		egress.BuildNodeEntityID(node.Protocol, node.Server, node.Port),
	} {
		if _, ok := policy.Disabled[key]; key != "" && ok {
			return true
		}
	}
	return false
}

func directProtocol(protocol string) bool {
	switch protocol {
	case "http", "https", "socks5", "socks5h":
		return true
	}
	return false
}

func loopback(host string) bool {
	host = egress.NormalizeServer(host)
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// Never turn completion / candidate enumeration into a remote probe sweep.
// For localhost, check literal loopbacks only, including IPv6-only listeners.
func listening(ctx context.Context, host, port string) bool {
	hosts := []string{host}
	if egress.NormalizeServer(host) == "localhost" {
		hosts = []string{"127.0.0.1", "::1"}
	}
	for _, h := range hosts {
		dialer := net.Dialer{}
		if loopback(h) {
			// Windows may delay a refused SYN. Leave time for IPv6 fallback.
			dialer.Timeout = 100 * time.Millisecond
		}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(h, port))
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

func (m *LeaseManager) livePool() *egress.PoolStateFile {
	if m.pool == nil {
		return nil
	}
	state, _ := egress.ReadLivePoolState(m.home, platform.ProcessAlive)
	return state
}

// Credentials live only in this attempt's node map, never the public view.
func (m *LeaseManager) candidateSnapshot(ctx context.Context) ([]Candidate, map[string]egress.ProxyNode) {
	items := []Candidate{}
	if m.ssh != nil {
		items = m.ssh.Candidates()
	}
	nodes, _ := egress.ReadProxyPoolNodes(m.home)
	byID := make(map[string]egress.ProxyNode, len(nodes))
	policy, policyErr := egress.ReadNodePolicyStrict(ctx, m.home)
	if policyErr != nil {
		return nil, nil
	}
	hasEngine := proxypoollease.Available(m.engineProvider())
	// The CLI completion request has a 650ms deadline. Share one small budget
	// across all local listeners; never start a core to build the list.
	local, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if state := m.livePool(); state != nil {
		proxy, err := url.Parse(state.ProxyURL)
		item := Candidate{ID: "pool", Name: "当前代理池", Source: "pool"}
		item.Available = err == nil && loopback(proxy.Hostname()) && listening(local, proxy.Hostname(), proxy.Port())
		if !item.Available {
			item.Error = "代理池入口未监听或不可达"
		}
		items = append(items, item)
	}
	for _, node := range nodes {
		if node.ID == "" || node.ID == "auto" || node.ID == "pool" {
			continue
		}
		byID[node.ID] = node
		if node.Raw["managedBy"] == "sshproxy" || strings.HasPrefix(node.ID, "ssh:") {
			continue
		}
		item := Candidate{ID: node.ID, Identity: node.ID, Name: node.Name, Source: "pool"}
		host := egress.NormalizeServer(node.Server)
		switch {
		case disabled(policy, node) || !nodeAvailable(node):
			item.Error = "节点已禁用或未就绪"
		case !directProtocol(node.Protocol) && !hasEngine:
			item.Error = "此协议需要已安装的代理内核"
		case loopback(host) && !listening(local, host, strconv.Itoa(node.Port)):
			item.Error = "本机代理端口未监听或不可达"
		default:
			item.Available = true
		}
		m.enrichCandidateGeo(&item, node.CountryCode, rawNodeString(node.Raw, "city"), rawNodeString(node.Raw, "region"), node.Name)
		items = append(items, item)
	}
	for i := range items {
		item := &items[i]
		if selector := proxyregion.IDSelector(item.ID); selector != item.ID {
			item.Selector = selector
		}
		if item.Source != "ssh" {
			continue
		}
		// A ready in-memory transport cannot override a disabled source,
		// an unpublished listener, or a different owner/generation.
		node, ok := byID[item.ID]
		if item.Available && (!ok || !nodeAvailable(node) || disabled(policy, node) || !m.ssh.matchesOutlet(node, item.Generation)) {
			item.Available, item.Error = false, "SSH 来源已停用或入口未就绪"
		}
		m.enrichCandidateGeo(item, "", "", "", "")
	}
	m.sortByPreference(items)
	return items, byID
}

func nodeAvailable(node egress.ProxyNode) bool {
	state := rawNodeString(node.Raw, "lifecycle")
	return node.Raw["enabled"] != false && node.Raw["available"] != false && (state == "" || state == "ready")
}

func (s *Supervisor) matchesOutlet(node egress.ProxyNode, generation uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[strings.TrimPrefix(node.ID, "ssh:")]
	return !s.closed && entry.ready() && entry.source != nil && entry.generation == generation && node.SubscriptionID == managedSourceID && node.Port == entry.port && node.Password == entry.token
}

// enrichCandidateGeo 把「解析出的真实出口位置」优先于「节点声明国家」写入候选。
// 未知地区保持为空；范围过滤会把空地区排除在外（fail closed）。
func (m *LeaseManager) enrichCandidateGeo(item *Candidate, declaredCountry, declaredCity, declaredRegion, nodeName string) {
	if item == nil {
		return
	}
	country := proxyregion.NormalizeCountry(declaredCountry)
	city := strings.TrimSpace(declaredCity)
	region := strings.TrimSpace(declaredRegion)
	source := ""
	if country != "" {
		source = "declared"
	}
	if m != nil && m.pool != nil && item.ID != "" {
		if geo := m.pool.NodeGeoByIdentity(item.ID); geo != nil {
			if resolvedCountry := proxyregion.NormalizeCountry(geo.Country); resolvedCountry != "" {
				country = resolvedCountry
				city = strings.TrimSpace(geo.City)
				region = strings.TrimSpace(geo.Region)
				source = "resolved"
			}
		}
	}
	item.Country = country
	item.City = city
	item.Region = region
	item.CityCode = proxyregion.CityCodeFor(country, city, nodeName)
	if item.CityCode != "" && source == "" {
		source = "declared"
	}
	item.GeoSource = source
}

func rawNodeString(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	value, _ := raw[key].(string)
	return strings.TrimSpace(value)
}

// Freeze scores for this sort. Only the synthetic current pool lacks a node ID.
func (m *LeaseManager) sortByPreference(result []Candidate) {
	at := time.Now().UnixMilli()
	scores := make(map[string]int, len(result))
	for _, item := range result {
		if item.Available && m.pool != nil {
			if item.Identity == "" {
				scores[item.ID] = egress.ScoreNeverProbed
			} else {
				scores[item.ID] = m.pool.NodePreferenceScoreByIdentity(item.ID, at)
			}
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.Available != right.Available {
			return left.Available
		}
		if scores[left.ID] != scores[right.ID] {
			return scores[left.ID] > scores[right.ID]
		}
		if left.Source != right.Source {
			return left.Source == "ssh"
		}
		return left.ID < right.ID
	})
}

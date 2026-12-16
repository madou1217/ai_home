package egress

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
)

const (
	// SyncUpstreamProbeLimit 是同步探测节点的数量上限，超过转为后台任务。
	SyncUpstreamProbeLimit = 12
	// MaxUpstreamProbeNodes 是单次探测允许的最大节点数。
	MaxUpstreamProbeNodes = 200
)

var accountRefRegex = regexp.MustCompile(`^acct_[a-f0-9]{20}$`)

// IsAccountRef 校验公开账号引用格式（acct_ + 20 位小写十六进制）。
func IsAccountRef(value string) bool {
	return accountRefRegex.MatchString(strings.TrimSpace(value))
}

// UpstreamPolicyPatch 描述 PUT /egress-upstreams/{id} 的局部更新载荷。
type UpstreamPolicyPatch struct {
	Rules             *[]UpstreamRule `json:"rules,omitempty"`
	EvidenceTTLMS     *int64          `json:"evidenceTtlMs,omitempty"`
	CredentialedProbe *bool           `json:"credentialedProbe,omitempty"`
}

// UpstreamVerdictView 是上游矩阵里单节点判定的展示对象。
type UpstreamVerdictView struct {
	Status string `json:"status"`
	Source string `json:"source"`
	Detail string `json:"detail"`
	Soft   bool   `json:"soft"`
	RuleID string `json:"ruleId"`
}

// UpstreamNodeRowView 是上游视图里的单行节点。
type UpstreamNodeRowView struct {
	LegacyIdentityUnique bool                   `json:"legacyIdentityUnique"`
	NodeID               string                 `json:"nodeId"`
	Name                 string                 `json:"name"`
	Identity             string                 `json:"identity"`
	Label                string                 `json:"label"`
	Geo                  *GeoLocation           `json:"geo"`
	GeoText              string                 `json:"geoText"`
	Groups               []string               `json:"groups"`
	Verdict              UpstreamVerdictView    `json:"verdict"`
	Evidence             *UpstreamEvidenceEntry `json:"evidence"`
}

// UpstreamAccountEgressSummary 是账号绑定的简明摘要。
type UpstreamAccountEgressSummary struct {
	Mode     string               `json:"mode"`
	Retired  bool                 `json:"retired"`
	Scope    *agyegress.PoolScope `json:"scope,omitempty"`
	Strategy string               `json:"strategy,omitempty"`
	ProxyURL string               `json:"proxyUrl,omitempty"`
}

// UpstreamAccountLaneView 是账号在池中的车道现状。
type UpstreamAccountLaneView struct {
	ActiveNode   string `json:"activeNode"`
	ActiveLabel  string `json:"activeLabel,omitempty"`
	Blocked      string `json:"blocked"`
	Strategy     string `json:"strategy,omitempty"`
	AllowedCount int    `json:"allowedCount"`
	ScopeCount   int    `json:"scopeCount"`
}

// UpstreamAccountNetworkView 是非池账号当前网络出口与地区判定。
type UpstreamAccountNetworkView struct {
	Exit     string       `json:"exit"`
	ProxyURL string       `json:"proxyUrl,omitempty"`
	Geo      *GeoLocation `json:"geo,omitempty"`
	GeoText  string       `json:"geoText,omitempty"`
	Stale    bool         `json:"stale,omitempty"`
	Status   string       `json:"status"`
	Source   string       `json:"source"`
	Detail   string       `json:"detail"`
}

// UpstreamAccountItem 是上游卡片下的单个账号状态。
type UpstreamAccountItem struct {
	AccountRef string                        `json:"accountRef"`
	Provider   string                        `json:"provider"`
	Label      string                        `json:"label"`
	Egress     *UpstreamAccountEgressSummary `json:"egress"`
	Lane       *UpstreamAccountLaneView      `json:"lane"`
	Network    *UpstreamAccountNetworkView   `json:"network"`
}

// UpstreamVerdictSummary 汇总节点判决计数。
type UpstreamVerdictSummary struct {
	Allowed int `json:"allowed"`
	Denied  int `json:"denied"`
	Pending int `json:"pending"`
	Unknown int `json:"unknown"`
}

// UpstreamViewItem 是单个上游的完整矩阵与账号视图。
type UpstreamViewItem struct {
	ID             string                  `json:"id"`
	Host           string                  `json:"host"`
	Providers      []string                `json:"providers"`
	Official       bool                    `json:"official"`
	Policy         UpstreamPolicy          `json:"policy"`
	EffectiveTTLMS int64                   `json:"effectiveTtlMs"`
	Hints          []UpstreamRule          `json:"hints"`
	Accounts       []UpstreamAccountItem   `json:"accounts"`
	UnboundCount   int                     `json:"unboundCount"`
	DeniedAccounts int                     `json:"deniedAccounts"`
	Nodes          []UpstreamNodeRowView   `json:"nodes"`
	Summary        UpstreamVerdictSummary  `json:"summary"`
	Evidence       []UpstreamEvidenceEntry `json:"evidence"`
}

// UpstreamGroupSummary 是自建分组摘要。
type UpstreamGroupSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ProfileName string `json:"profileName"`
	Size        int    `json:"size"`
}

// UpstreamPoolSection 是上游页顶部出口池摘要。
type UpstreamPoolSection struct {
	Starting     bool       `json:"starting,omitempty"`
	Ready        bool       `json:"ready"`
	NodeCount    int        `json:"nodeCount"`
	GeoKnown     int        `json:"geoKnown"`
	Lanes        []LaneView `json:"lanes"`
	LaneOverflow []string   `json:"laneOverflow"`
}

// DirectGeoSnapshot 是本机直连出口的地理位置摘要。
type DirectGeoSnapshot struct {
	Geo     GeoLocation `json:"geo"`
	GeoText string      `json:"geoText"`
	At      int64       `json:"at"`
	Stale   bool        `json:"stale"`
}

// NetworkSectionView 承载本机直连网络位置。
type NetworkSectionView struct {
	Direct *DirectGeoSnapshot `json:"direct"`
}

// EgressUpstreamsView 是 GET /egress-upstreams 的完整响应结构。
type EgressUpstreamsView struct {
	OK         bool                   `json:"ok"`
	Upstreams  []UpstreamViewItem     `json:"upstreams"`
	Groups     []UpstreamGroupSummary `json:"groups"`
	Pool       UpstreamPoolSection    `json:"pool"`
	Network    NetworkSectionView     `json:"network"`
	ServerTime int64                  `json:"serverTime"`
	Probing    bool                   `json:"probing"`
}

// UpstreamProbeHTTPResult 是 POST /egress-upstreams/{id}/probe 的响应体。
type UpstreamProbeHTTPResult struct {
	OK             bool                  `json:"ok"`
	Error          string                `json:"error,omitempty"`
	Results        []UpstreamProbeResult `json:"results,omitempty"`
	Background     bool                  `json:"background,omitempty"`
	AlreadyRunning bool                  `json:"alreadyRunning,omitempty"`
	Count          int                   `json:"count,omitempty"`
}

func bindingSummaryFromRecord(b *agyegress.Binding) *UpstreamAccountEgressSummary {
	if b == nil {
		return nil
	}
	out := &UpstreamAccountEgressSummary{
		Mode:    b.Mode,
		Retired: b.Retired,
	}
	if b.Mode == agyegress.ModePool {
		out.Scope = b.PoolScope
		out.Strategy = b.PoolStrategy
	}
	if b.Mode == agyegress.ModeURL {
		out.ProxyURL = RedactProxyURL(b.ProxyURL)
	}
	if b.Mode == agyegress.ModeSSH {
		// ssh:<connectionId> 是稳定引用，不含凭据，可直接展示。
		out.ProxyURL = strings.TrimSpace(b.ProxyURL)
	}
	return out
}

func networkExitFor(ctx context.Context, manager *Manager, binding *agyegress.Binding, upstream *UpstreamInfo, cfg ServerConfigEgress) (kind string, proxyURL string, include bool) {
	if binding != nil {
		runtime, ok := strategyRuntimeFor(binding.Mode)
		if !ok {
			return "", "", false
		}
		return runtime.Display(ctx, manager, binding, upstream)
	}
	resolved := ResolveServerProxyConfig(upstream.BaseURL, cfg)
	if resolved != "" {
		return "proxy", resolved, true
	}
	return "direct", "", true
}

// BuildUpstreamsView 构建与 Node buildEgressUpstreamView 完全对齐的上游策略与节点判定视图。
func (m *Manager) BuildUpstreamsView(ctx context.Context, accountRefFilter string) (*EgressUpstreamsView, error) {
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	nowMS := snap.plannedAt
	accountsList, bindingsList := snap.accounts, snap.bindings
	starting := false
	if !snap.ready && m.supervisor != nil && hasActivePoolBinding(bindingsList) {
		// 只展示本次读取的状态。复用已有后台启动与退避，不在 GET 等待内核或重新规划。
		starting = m.EnsurePoolStarted(ctx) || m.supervisor.IsStarting()
	}
	srvCfg := ReadServerConfigEgress(ctx, m.aiHomeDir)

	accountsByRef := make(map[string]AccountRecord, len(accountsList))
	for _, acc := range accountsList {
		if acc.AccountRef != "" {
			if _, exists := accountsByRef[acc.AccountRef]; !exists {
				accountsByRef[acc.AccountRef] = acc
			}
		}
	}
	bindingsByRef := make(map[string]agyegress.Binding, len(bindingsList))
	for _, rec := range bindingsList {
		if rec.AccountRef != "" {
			bindingsByRef[rec.AccountRef] = rec.Binding
		}
	}

	nodeLabelByName := make(map[string]string, len(snap.snapshots))
	for _, s := range snap.snapshots {
		nodeLabelByName[s.Name] = s.Label
	}

	laneByAccount := make(map[string]LaneView)
	for _, lv := range snap.lanes {
		// 池未运行时也会返回“规划车道”（proxyUrl 为空）；它没有数据面，
		// 不能当成账号正在使用的出口，否则页面会把计划节点误显示为生效节点。
		if strings.TrimSpace(lv.ProxyURL) == "" {
			continue
		}
		for _, ref := range lv.Accounts {
			if _, exists := laneByAccount[ref]; !exists {
				laneByAccount[ref] = lv
			}
		}
	}

	upstreams := ListUpstreams(snap.overrides, accountsList)
	filterRef := strings.TrimSpace(accountRefFilter)
	if filterRef != "" {
		filtered := make([]*UpstreamInfo, 0, len(upstreams))
		for _, u := range upstreams {
			for _, ref := range u.Accounts {
				if ref == filterRef {
					filtered = append(filtered, u)
					break
				}
			}
		}
		upstreams = filtered
	}

	decisions, err := m.viewDecisions(ctx, upstreams, srvCfg)
	if err != nil {
		return nil, err
	}
	nodeRefs := snap.refs
	viewItems := make([]UpstreamViewItem, 0, len(upstreams))
	for _, upstream := range upstreams {
		dc := decisions[upstream.ID]
		resolveDecisionNodeRefs(dc, nodeRefs)
		ttlMS := dc.TTLMS
		if ttlMS <= 0 {
			ttlMS = DefaultEvidenceTTLMS
		}
		verdicts := EvaluateNodesForUpstream(dc, upstream, upstream.Provider, "", snap.plannerNode, nowMS)
		nodeRows := make([]UpstreamNodeRowView, 0, len(snap.plannerNode))
		summary := UpstreamVerdictSummary{}

		for _, node := range snap.plannerNode {
			v, ok := verdicts[node.Name]
			if !ok {
				v = ExitVerdict{Status: "unknown", Source: "none"}
			}
			// 位置已知且未命中拒绝规则/实测否定：界面与规划统一显示为「允许（未实测）」。
			if v.Status == "unknown" && !v.GeoPending && node.Geo != nil && strings.TrimSpace(node.Geo.Country) != "" {
				v.Status = "allowed"
				v.Source = "geo"
				v.Soft = true
				v.Detail = "位置未命中拒绝规则（未实测）"
			}
			var evCopy *UpstreamEvidenceEntry
			key := NodeExitKey(node.NodeID)
			rawEv, hasEv := dc.Evidence[key]
			unique := nodeRefs.resolve(node.Identity) == node.NodeID
			if !hasEv && unique {
				key = NodeExitKey(node.Identity)
				rawEv, hasEv = dc.Evidence[key]
			}
			if hasEv && (rawEv.Endpoint == "" || rawEv.Endpoint == node.Identity) && (rawEv.NodeID == "" || rawEv.NodeID == node.NodeID) && rawEv.AccountRef == "" {
				c := rawEv
				c.ExitKey = key
				c.Expired = rawEv.At+ttlMS <= nowMS
				evCopy = &c
			}
			displayStatus := v.Status
			detail := v.Detail
			if v.GeoPending {
				displayStatus = "pending"
				detail = "等待查询出口位置"
			}
			switch displayStatus {
			case "allowed":
				summary.Allowed++
			case "denied":
				summary.Denied++
			case "pending":
				summary.Pending++
			default:
				summary.Unknown++
			}
			soft := v.Soft || (v.Evidence != nil && v.Evidence.Status == "reachable")
			groupsList := make([]string, 0, len(node.Groups))
			for gid := range node.Groups {
				groupsList = append(groupsList, gid)
			}
			sort.Strings(groupsList)
			nodeRows = append(nodeRows, UpstreamNodeRowView{
				LegacyIdentityUnique: unique,
				NodeID:               node.NodeID,
				Name:                 node.Name,
				Identity:             node.Identity,
				Label:                node.Label,
				Geo:                  node.Geo,
				GeoText:              DescribeGeo(node.Geo),
				Groups:               groupsList,
				Verdict: UpstreamVerdictView{
					Status: displayStatus,
					Source: v.Source,
					Detail: detail,
					Soft:   soft,
					RuleID: v.RuleID,
				},
				Evidence: evCopy,
			})
		}

		accountItems := make([]UpstreamAccountItem, 0, len(upstream.Accounts))
		unboundCount := 0
		deniedAccounts := 0
		for _, ref := range upstream.Accounts {
			acc, hasAcc := accountsByRef[ref]
			if !hasAcc {
				acc = AccountRecord{AccountRef: ref}
			}
			var bindingPtr *agyegress.Binding
			if b, hasB := bindingsByRef[ref]; hasB {
				bc := b
				bindingPtr = &bc
			} else {
				unboundCount++
			}
			planInfo := snap.plan.Accounts[ref]

			var laneView *UpstreamAccountLaneView
			if lv, hasLane := laneByAccount[ref]; hasLane {
				allowedCount := 0
				scopeCount := 0
				if planInfo != nil {
					allowedCount = planInfo.Allowed
					scopeCount = planInfo.InScope
				}
				laneView = &UpstreamAccountLaneView{
					ActiveNode:   lv.ActiveNode,
					ActiveLabel:  nodeLabelByName[lv.ActiveNode],
					Blocked:      lv.Blocked,
					Strategy:     lv.Strategy,
					AllowedCount: allowedCount,
					ScopeCount:   scopeCount,
				}
			} else if planInfo != nil {
				blocked := planInfo.BlockedReason
				if blocked == "" {
					blocked = "egress_pool_lane_not_ready"
				}
				laneView = &UpstreamAccountLaneView{
					ActiveNode:   "",
					Blocked:      blocked,
					AllowedCount: planInfo.Allowed,
					ScopeCount:   planInfo.InScope,
				}
			}

			var netView *UpstreamAccountNetworkView
			exitKind, proxyURL, include := networkExitFor(ctx, m, bindingPtr, upstream, srvCfg)
			// 没有 mihomo 车道时，展示 HTTP/SOCKS/SSH 直连池选出的节点；
			// 这样账号行不会误显示“出口池无可用节点”。
			if bindingPtr != nil && bindingPtr.Mode == agyegress.ModePool && (laneView == nil || laneView.ActiveNode == "") {
				if endpoint, endpointErr := SelectEndpointPoolProxyStable(ctx, m.aiHomeDir, ref, bindingPtr); endpointErr == nil && endpoint != nil {
					laneView = nil
					exitKind, proxyURL, include = agyegress.ModePool, endpoint.ProxyURL, true
				}
			}
			if include && exitKind != "system" {
				geoEntry := m.geoCache.PeekExitGeo(proxyURL)
				netVerdict := EvaluateNetworkExit(dc, geoEntry, nowMS)
				var g *GeoLocation
				gText := ""
				stale := false
				if geoEntry != nil {
					gc := geoEntry.Geo
					g = &gc
					gText = DescribeGeo(g)
					stale = geoEntry.Stale
				}
				status := "allowed"
				source := "none"
				detail := "该上游没有地区规则"
				if netVerdict != nil {
					status = netVerdict.Status
					source = netVerdict.Source
					detail = netVerdict.Detail
				}
				if status == "denied" {
					deniedAccounts++
				}
				netView = &UpstreamAccountNetworkView{
					Exit:     exitKind,
					ProxyURL: RedactProxyURL(proxyURL),
					Geo:      g,
					GeoText:  gText,
					Stale:    stale,
					Status:   status,
					Source:   source,
					Detail:   detail,
				}
			} else if include {
				netView = &UpstreamAccountNetworkView{
					Exit:   "system",
					Status: "unknown",
					Source: "none",
					Detail: "系统代理的出口位置在请求时判定",
				}
			}

			accountItems = append(accountItems, UpstreamAccountItem{
				AccountRef: ref,
				Provider:   strings.TrimSpace(acc.Provider),
				Label:      acc.AccountLabel(),
				Egress:     bindingSummaryFromRecord(bindingPtr),
				Lane:       laneView,
				Network:    netView,
			})
		}

		evidenceList := make([]UpstreamEvidenceEntry, 0, len(dc.Evidence))
		labels := make(map[string]string, len(nodeRows)*2)
		for _, row := range nodeRows {
			labels[NodeExitKey(row.NodeID)] = row.Label
			if nodeRefs.resolve(row.Identity) == row.NodeID {
				labels[NodeExitKey(row.Identity)] = row.Label
			}
		}
		for exitKey, entry := range dc.Evidence {
			if entry.AccountRef != "" {
				continue
			}
			item := entry
			item.ExitKey = exitKey
			item.Expired = entry.At+ttlMS <= nowMS
			item.Node = labels[exitKey]
			evidenceList = append(evidenceList, item)
		}
		sort.Slice(evidenceList, func(i, j int) bool {
			return evidenceList[i].At > evidenceList[j].At
		})

		providers := upstream.Providers
		if providers == nil {
			providers = []string{}
		}
		hints := dc.Hints
		if hints == nil {
			hints = []UpstreamRule{}
		}

		viewItems = append(viewItems, UpstreamViewItem{
			ID:             upstream.ID,
			Host:           upstream.Host,
			Providers:      providers,
			Official:       upstream.Official,
			Policy:         dc.Policy,
			EffectiveTTLMS: ttlMS,
			Hints:          hints,
			Accounts:       accountItems,
			UnboundCount:   unboundCount,
			DeniedAccounts: deniedAccounts,
			Nodes:          nodeRows,
			Summary:        summary,
			Evidence:       evidenceList,
		})
	}

	groupSummaries := make([]UpstreamGroupSummary, 0, len(snap.catalog))
	for _, g := range snap.catalog {
		groupSummaries = append(groupSummaries, UpstreamGroupSummary{
			ID:          g.ID,
			Name:        g.Name,
			ProfileName: g.ProfileName,
			Size:        len(g.Identities),
		})
	}

	geoKnown := 0
	for _, n := range snap.plannerNode {
		if n.Geo != nil && strings.TrimSpace(n.Geo.Country) != "" {
			geoKnown++
		}
	}

	directEntry := m.geoCache.PeekExitGeo("")
	var directSnap *DirectGeoSnapshot
	if directEntry != nil {
		directSnap = &DirectGeoSnapshot{
			Geo:     directEntry.Geo,
			GeoText: DescribeGeo(&directEntry.Geo),
			At:      directEntry.At,
			Stale:   directEntry.Stale,
		}
	}
	if !m.disableAutoDirectGeo && (directEntry == nil || directEntry.Stale) {
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _ = m.geoCache.RefreshExitGeo(bgCtx, "")
		}()
	}

	m.probeJobMu.Lock()
	probing := m.backgroundProbe
	m.probeJobMu.Unlock()

	lanesOut := snap.lanes
	if lanesOut == nil {
		lanesOut = []LaneView{}
	}
	overflowOut := snap.overflow
	if overflowOut == nil {
		overflowOut = []string{}
	}

	return &EgressUpstreamsView{
		OK:        true,
		Upstreams: viewItems,
		Groups:    groupSummaries,
		Pool: UpstreamPoolSection{
			Starting:     starting,
			Ready:        snap.ready,
			NodeCount:    len(snap.plannerNode),
			GeoKnown:     geoKnown,
			Lanes:        lanesOut,
			LaneOverflow: overflowOut,
		},
		Network:    NetworkSectionView{Direct: directSnap},
		ServerTime: nowMS,
		Probing:    probing,
	}, nil
}

// RefreshDirectNetworkGeo 强制重新查询本机当前出口位置。
func (m *Manager) RefreshDirectNetworkGeo(ctx context.Context) (*NetworkGeoEntry, error) {
	entry, err := m.geoCache.RefreshExitGeo(ctx, "")
	if err != nil {
		return nil, err
	}
	m.EmitChanged("network")
	return entry, nil
}

// UpdateUpstreamPolicy 更新指定上游的地区规则、实测有效期与探测配置。
func (m *Manager) UpdateUpstreamPolicy(ctx context.Context, upstreamID string, patch UpstreamPolicyPatch) (UpstreamPolicy, error) {
	id := NormalizeUpstreamID(upstreamID)
	if id == "" {
		return UpstreamPolicy{}, fmt.Errorf("invalid_upstream_id")
	}
	current := ReadUpstreamPolicy(ctx, m.aiHomeDir, id)
	next := current
	if patch.Rules != nil {
		next.Rules = *patch.Rules
	}
	if patch.EvidenceTTLMS != nil {
		next.EvidenceTTLMS = *patch.EvidenceTTLMS
	}
	if patch.CredentialedProbe != nil {
		next.CredentialedProbe = *patch.CredentialedProbe
	}
	written, err := WriteUpstreamPolicy(ctx, m.aiHomeDir, id, next, m.nowMS())
	if err != nil {
		return UpstreamPolicy{}, err
	}
	_ = m.ReconcileLanes(ctx)
	m.EmitChanged("policy")
	return written, nil
}

func (m *Manager) findUpstream(ctx context.Context, upstreamID string) (*UpstreamInfo, bool) {
	id := NormalizeUpstreamID(upstreamID)
	if id == "" {
		return nil, false
	}
	accounts, _ := ListKnownAccounts(ctx, m.aiHomeDir)
	overrides := ReadServerUpstreamOverrides(ctx, m.aiHomeDir)
	for _, u := range ListUpstreams(overrides, accounts) {
		if u.ID == id {
			return u, true
		}
	}
	return nil, false
}

// ResetUpstreamEvidence 清空指定上游（或指定 exitKeys）的历史实测记录。
func (m *Manager) ResetUpstreamEvidence(ctx context.Context, upstreamID string, exitKeys []string) (int, int, string) {
	upstream, ok := m.findUpstream(ctx, upstreamID)
	if !ok {
		return 0, http.StatusNotFound, "upstream_not_found"
	}
	for _, key := range exitKeys {
		if strings.TrimSpace(key) == "" {
			return 0, http.StatusBadRequest, "invalid_evidence_key"
		}
	}
	removed, err := resetEvidence(ctx, m.aiHomeDir, upstream.ID, exitKeys, m.nowMS())
	if err != nil {
		return 0, http.StatusConflict, "egress_evidence_write_failed"
	}
	_ = m.ReconcileLanes(ctx)
	m.EmitChanged("evidence-reset")
	return removed, http.StatusOK, ""
}

// StartUpstreamProbe 对指定上游启动同步或后台节点探测。
func (m *Manager) StartUpstreamProbe(ctx context.Context, upstreamID string, requestedNodes []string) (UpstreamProbeHTTPResult, int) {
	upstream, ok := m.findUpstream(ctx, upstreamID)
	if !ok {
		return UpstreamProbeHTTPResult{OK: false, Error: "upstream_not_found"}, http.StatusNotFound
	}
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil || !snap.ready {
		return UpstreamProbeHTTPResult{OK: false, Error: "egress_pool_not_ready"}, http.StatusConflict
	}

	knownSet := make(map[string]string, len(snap.snapshots)*2)
	allNames := make([]string, 0, len(snap.snapshots))
	for _, s := range snap.snapshots {
		knownSet[s.Name] = s.NodeID
		knownSet[s.NodeID] = s.NodeID
		allNames = append(allNames, s.NodeID)
	}

	var names []string
	if len(requestedNodes) > 0 {
		seen := make(map[string]bool)
		for _, raw := range requestedNodes {
			if id := knownSet[strings.TrimSpace(raw)]; id != "" && !seen[id] {
				seen[id] = true
				names = append(names, id)
				if len(names) >= MaxUpstreamProbeNodes {
					break
				}
			}
		}
	} else {
		if len(allNames) > MaxUpstreamProbeNodes {
			names = append(names, allNames[:MaxUpstreamProbeNodes]...)
		} else {
			names = allNames
		}
	}

	if len(names) == 0 {
		return UpstreamProbeHTTPResult{OK: false, Error: "no_nodes_to_probe"}, http.StatusBadRequest
	}

	runBatch := func(runCtx context.Context) []UpstreamProbeResult {
		results := make([]UpstreamProbeResult, 0, len(names))
		for _, name := range names {
			geo, _ := m.LookupNodeGeo(runCtx, name, false)
			res := m.ProbeUpstreamViaNode(runCtx, upstream, name)
			res.Geo = geo
			results = append(results, res)
		}
		_ = m.ReconcileLanes(runCtx)
		m.EmitChanged("probe")
		return results
	}

	if len(names) <= SyncUpstreamProbeLimit {
		results := runBatch(ctx)
		return UpstreamProbeHTTPResult{OK: true, Results: results}, http.StatusOK
	}

	m.probeJobMu.Lock()
	if m.backgroundProbe {
		m.probeJobMu.Unlock()
		return UpstreamProbeHTTPResult{
			OK:             true,
			Background:     true,
			AlreadyRunning: true,
			Count:          len(names),
		}, http.StatusAccepted
	}
	m.backgroundProbe = true
	m.probeJobMu.Unlock()

	go func() {
		defer func() {
			m.probeJobMu.Lock()
			m.backgroundProbe = false
			m.probeJobMu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_ = runBatch(bgCtx)
	}()

	return UpstreamProbeHTTPResult{
		OK:         true,
		Background: true,
		Count:      len(names),
	}, http.StatusAccepted
}

// ValidateAccountPath 校验账号级出口 API 的 provider 与 accountRef 路径参数。
func (m *Manager) ValidateAccountPath(ctx context.Context, provider string, accountRef string) (*AccountRecord, int, string) {
	normProvider := strings.ToLower(strings.TrimSpace(provider))
	normRef := strings.TrimSpace(accountRef)
	if normProvider == "" || !IsAccountRef(normRef) {
		return nil, http.StatusBadRequest, "invalid_account_path"
	}
	acc, found, err := ResolveAccount(ctx, m.aiHomeDir, normRef)
	if err != nil || !found {
		return nil, http.StatusNotFound, "account_not_found"
	}
	if strings.ToLower(strings.TrimSpace(acc.Provider)) != normProvider {
		return nil, http.StatusConflict, "account_provider_mismatch"
	}
	acc.AccountRef = normRef
	acc.Provider = normProvider
	return &acc, http.StatusOK, ""
}

// BuildAccountEgressRuntimeView 组装单账号出口运行时与最近实测视图。
func (m *Manager) BuildAccountEgressRuntimeView(ctx context.Context, account AccountRecord) map[string]any {
	assignment, _ := m.assignments.GetAssignment(ctx, account.AccountRef)
	snap, _ := m.loadRuntimeSnapshot(ctx)

	var matchedLane *LaneView
	var nodeInfo map[string]any
	nodeID := ""
	runtimeName := ""
	proxyURL := ""
	exitIP := ""
	if snap != nil {
		for _, lv := range snap.lanes {
			for _, ref := range lv.Accounts {
				if ref == account.AccountRef {
					copyLV := lv
					matchedLane = &copyLV
					break
				}
			}
			if matchedLane != nil {
				break
			}
		}
		if matchedLane != nil {
			runtimeName = strings.TrimSpace(matchedLane.ActiveNode)
			proxyURL = strings.TrimSpace(matchedLane.ProxyURL)
			for _, s := range snap.snapshots {
				if s.Name == runtimeName && runtimeName != "" {
					nodeID = s.NodeID
					if s.Geo != nil && s.Geo.At > 0 && s.Geo.At+m.nodeGeoTTLMS > snap.plannedAt {
						exitIP = s.Geo.IP
					}
					nodeInfo = map[string]any{
						"nodeId":      s.NodeID,
						"identity":    s.Identity,
						"name":        s.Name,
						"runtimeName": s.Name,
						"label":       s.Label,
						"protocol":    s.Protocol,
						"server":      s.Server,
						"port":        s.Port,
					}
					break
				}
			}
			if nodeID == "" {
				nodeID = matchedLane.ActiveNodeID
			}
		}
	}

	var lanePayload any = nil
	if matchedLane != nil {
		laneMap := map[string]any{
			"index":        matchedLane.Index,
			"key":          matchedLane.Key,
			"proxyUrl":     matchedLane.ProxyURL,
			"activeNode":   matchedLane.ActiveNode,
			"activeNodeId": matchedLane.ActiveNodeID,
			"allowedCount": matchedLane.AllowedCount,
			"accounts":     matchedLane.Accounts,
			"strategy":     matchedLane.Strategy,
			"upstream":     matchedLane.Upstream,
			"blocked":      matchedLane.Blocked,
			"accountRef":   account.AccountRef,
			"nodeId":       nodeID,
		}
		if matchedLane.SessionSlot != nil {
			laneMap["sessionSlot"] = *matchedLane.SessionSlot
		}
		lanePayload = laneMap
	}

	evidence := m.evidence.ListEvidence(ctx, ScopedEvidenceQuery{
		AccountRef:    account.AccountRef,
		Provider:      account.Provider,
		IncludeLegacy: false,
	})
	if evidence == nil {
		evidence = []UpstreamEvidenceEntry{}
	}
	// Never present an account's last historical verdict as the verdict for
	// a new node, upstream, credential generation or route. Use the planner.
	var verdictPayload *ExitVerdict
	if snap != nil && nodeID != "" {
		if pos, ok := snap.refs.byID[nodeID]; ok && pos < len(snap.plannerNode) {
			upstream := ResolveAccountUpstream(snap.overrides, account)
			if dc := ReadUpstreamDecisionContext(ctx, m.aiHomeDir, upstream); dc != nil {
				dc.ScopedEvidence = m.evidence.ListEvidence(ctx, ScopedEvidenceQuery{UpstreamID: upstream.ID})
				resolveDecisionNodeRefs(dc, snap.refs)
				verdicts := EvaluateNodesForUpstream(dc, upstream, account.Provider, account.AccountRef, snap.plannerNode[pos:pos+1], snap.plannedAt)
				if verdict, found := verdicts[runtimeName]; found {
					if verdict.GeoPending {
						verdict.Status = "pending"
					}
					verdictPayload = &verdict
				}
			}
		}
	}

	return map[string]any{
		"accountRef":  account.AccountRef,
		"assignment":  assignment,
		"lane":        lanePayload,
		"node":        nodeInfo,
		"nodeId":      nodeID,
		"runtimeName": runtimeName,
		"proxyUrl":    proxyURL,
		"exitIp":      exitIP,
		"evidence":    evidence,
		"verdict":     verdictPayload,
	}
}

// GetAccountEgressRuntime 返回 GET /accounts/{provider}/{accountRef}/egress-runtime 完整响应体。
func (m *Manager) GetAccountEgressRuntime(ctx context.Context, account AccountRecord) map[string]any {
	view := m.BuildAccountEgressRuntimeView(ctx, account)
	view["ok"] = true
	view["account"] = account
	return view
}

// PutAccountEgressAssignment 校验并写入账号出口池分配方案，同步触发车道重排。
func (m *Manager) PutAccountEgressAssignment(ctx context.Context, account AccountRecord, rawBody map[string]any) (map[string]any, int, string) {
	candidate := make(map[string]any)
	if v, present := rawBody["assignment"]; present {
		sub, ok := v.(map[string]any)
		if !ok || sub == nil {
			return nil, http.StatusBadRequest, "invalid_assignment"
		}
		for k, v := range sub {
			candidate[k] = v
		}
	} else {
		for k, v := range rawBody {
			candidate[k] = v
		}
	}
	candidate["accountRef"] = account.AccountRef
	assignment, err := NormalizeAccountEgressAssignmentFromMap(candidate)
	if err != nil {
		if code := errorsIsContractCode(err); code != "" {
			return nil, http.StatusBadRequest, code
		}
		return nil, http.StatusBadRequest, "invalid_assignment"
	}

	defer m.BeginAccountTransition(account.AccountRef)()
	defer m.withAccountMutLock(account.AccountRef)()
	if err := m.ResolvePoolReferences(&assignment); err != nil {
		return nil, http.StatusBadRequest, err.Error()
	}
	store := agyegress.NewStore(m.aiHomeDir)
	written, err := store.ReplacePool(ctx, account.AccountRef, assignment.Scope, assignment.Strategy, assignment.Constraints())
	if err != nil {
		return nil, http.StatusConflict, "egress_binding_write_failed"
	}
	assignment.UpdatedAt = written.UpdatedAtMS
	reason := ""
	if !m.IsPoolReady() && m.supervisor != nil && m.supervisor.enabled {
		if result := m.StartPool(ctx); !result.OK {
			reason = result.Error
		}
	} else if err := m.ReconcileLanes(ctx); err != nil {
		reason = err.Error()
	}
	m.EmitChanged("assignment")
	runtime := m.BuildAccountEgressRuntimeView(ctx, account)
	if reason == "" && stringField(runtime["proxyUrl"]) == "" {
		if lane, ok := runtime["lane"].(map[string]any); ok {
			reason = stringField(lane["blocked"])
		}
		if reason == "" {
			reason = "egress_pool_lane_not_ready"
		}
	}
	apply := map[string]any{"ok": reason == "", "applied": reason == "", "status": "applied"}
	if reason != "" {
		apply["status"] = "saved_not_applied"
		apply["error"] = reason
	}
	return map[string]any{"ok": true, "assignment": assignment, "runtime": runtime, "apply": apply}, http.StatusOK, ""
}

func hasActivePoolBinding(bindings []AccountBindingRecord) bool {
	for _, rec := range bindings {
		if !rec.Binding.Retired && rec.Binding.Mode == agyegress.ModePool {
			return true
		}
	}
	return false
}

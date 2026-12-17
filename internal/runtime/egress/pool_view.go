package egress

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DescribePool 返回 WebUI 出口池面板数据（支持全量与筛选分页两种口径）。
func (m *Manager) DescribePool(ctx context.Context, query PoolQueryOptions) (*PoolDescribeResult, string, error) {
	snap, err := m.loadRuntimeSnapshot(ctx)
	if err != nil {
		return nil, "", err
	}
	nowMS := m.nowMS()
	boundAccounts := boundAccountSummaries(snap.bindings)
	if boundAccounts == nil {
		boundAccounts = []BoundAccountSummary{}
	}

	if !snap.available {
		return &PoolDescribeResult{
			Available:     false,
			Pools:         snap.membership.directory.summaries,
			Status:        nil,
			Nodes:         []NodeSnapshotView{},
			Events:        []HealthEvent{},
			NodePolicy:    nil,
			BoundAccounts: boundAccounts,
			ServerTime:    nowMS,
			Version:       "",
		}, "", nil
	}

	activeIndex := -1
	coolingCount := 0
	for idx, n := range snap.snapshots {
		if n.Name == snap.activeNode {
			activeIndex = idx
		}
		if n.Cooling {
			coolingCount++
		}
	}
	proxyURL := ""
	probePort := 0
	if snap.ready && snap.state != nil {
		proxyURL = snap.state.ProxyURL
	}
	laneSlots := DefaultLaneSlots
	if snap.cfg != nil {
		if snap.cfg.ProbePort > 0 {
			probePort = snap.cfg.ProbePort
		}
		if len(snap.cfg.LanePorts) > 0 {
			laneSlots = len(snap.cfg.LanePorts)
		}
		if proxyURL == "" && snap.ready && snap.cfg.MixedPort > 0 {
			proxyURL = fmt.Sprintf("http://127.0.0.1:%d", snap.cfg.MixedPort)
		}
	}

	policySummary := DescribeNodePolicy(snap.policy)
	status := &PoolStatusView{
		Ready:           snap.ready,
		ProxyURL:        proxyURL,
		NodeCount:       len(snap.snapshots),
		ActiveNodeIndex: activeIndex,
		ActiveNode:      snap.activeNode,
		WorkDir:         filepath.Join(m.aiHomeDir, "run", "egress-pool"),
		LastError:       snap.lastError,
		CoolingCount:    coolingCount,
		ProbeIntervalMS: DefaultProbeIntervalMS,
		ProbePort:       probePort,
		LaneSlots:       laneSlots,
		Lanes:           snap.lanes,
		LaneOverflow:    snap.overflow,
	}

	if activeIndex >= 0 {
		status.ActiveNodeID = snap.snapshots[activeIndex].NodeID
		status.ActiveNodeLabel = snap.snapshots[activeIndex].Label
	}
	directory := snap.membership.directory
	result := &PoolDescribeResult{
		Available: true, Status: status, Events: snap.events, Pools: directory.summaries,
		NodePolicy: &policySummary, BoundAccounts: boundAccounts, ServerTime: nowMS,
	}
	result.Nodes, result.NodeCounts, result.Pagination = snap.queryPoolNodes(query)
	// Hash the response, not just probe counters. Exclude the clock and
	// relative cooldown, which are derived from absolute times by the client.
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{query, status, policySummary, boundAccounts, result.Events, result.Pools, result.NodeCounts, result.Pagination}); err != nil {
		return nil, "", err
	}
	for _, n := range result.Nodes {
		n.CooldownRemainingMS = 0
		if err := enc.Encode(n); err != nil {
			return nil, "", err
		}
	}
	result.Version = fmt.Sprintf("%x", h.Sum(nil)[:16])
	return result, fmt.Sprintf(`W/"%s"`, result.Version), nil
}

// Filter by pool first. An absent or recently deleted ID is an empty set,
// never an implicit all-nodes query. Sort positions, copy only returned rows.
func (snap *runtimeSnapshot) queryPoolNodes(q PoolQueryOptions) ([]NodeSnapshotView, *PoolNodeCounts, *PoolPagination) {
	d := snap.membership.directory
	nodes := snap.snapshots
	var counts PoolNodeCounts
	var indices []int
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	visit := func(i int) {
		n := &nodes[i]
		counts.add(n)
		if matchesPoolFilter(n, q.Filter) && matchesPoolQuery(n, needle) {
			indices = append(indices, i)
		}
	}
	if id := strings.TrimSpace(q.PoolID); id == "" {
		indices = make([]int, 0, len(nodes))
		for i := range nodes {
			visit(i)
		}
	} else if pos, ok := d.byPool[id]; ok {
		for _, id := range d.pools[pos].NodeIDs {
			visit(snap.refs.byID[id])
		}
	}
	var pagination *PoolPagination
	if q.HasPage {
		sort.Slice(indices, func(i, j int) bool {
			a, b := indices[i], indices[j]
			return poolNodeLess(&nodes[a], &nodes[b], snap.activeNode, a < b)
		})
		start, end, page := poolPage(len(indices), q.Page, q.PageSize)
		indices, pagination = indices[start:end], &page
	}
	result := make([]NodeSnapshotView, len(indices))
	for i, idx := range indices {
		result[i] = nodes[idx]
		result[i].PoolIDs = d.byNode[nodes[idx].NodeID]
	}
	return result, &counts, pagination
}

func matchesPoolQuery(n *NodeSnapshotView, needle string) bool {
	return needle == "" || strings.Contains(strings.ToLower(n.NodeID), needle) ||
		strings.Contains(strings.ToLower(n.Name), needle) || strings.Contains(strings.ToLower(n.Label), needle) ||
		strings.Contains(strings.ToLower(n.Protocol), needle) || strings.Contains(strings.ToLower(n.Server)+":"+strconv.Itoa(n.Port), needle)
}

func matchesPoolFilter(node *NodeSnapshotView, filter string) bool {
	switch filter {
	case "blocked":
		return node.Blocked
	case "cooling":
		return node.Cooling
	case "healthy":
		probeFailed := node.Probe != nil && !node.Probe.OK
		return !node.Blocked && !node.Cooling && !probeFailed
	case "used":
		return node.Uses > 0
	default:
		return true
	}
}

// FilterPoolNodes 按类别和关键字筛选节点。
func FilterPoolNodes(nodes []NodeSnapshotView, filter string, query string) []NodeSnapshotView {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]NodeSnapshotView, 0, len(nodes))
	for _, node := range nodes {
		if !matchesPoolFilter(&node, filter) {
			continue
		}
		if !matchesPoolQuery(&node, needle) {
			continue
		}
		out = append(out, node)
	}
	return out
}

// SortPoolNodes 按与 Node/WebUI 完全一致的顺序排列：当前出口置顶 -> 冷却中 -> 冷却剩余最短 -> 最近使用。
func SortPoolNodes(nodes []NodeSnapshotView, activeNode string) []NodeSnapshotView {
	active := strings.TrimSpace(activeNode)
	out := make([]NodeSnapshotView, len(nodes))
	copy(out, nodes)
	sort.SliceStable(out, func(i, j int) bool {
		return poolNodeLess(&out[i], &out[j], active, false)
	})
	return out
}

func poolNodeLess(a, b *NodeSnapshotView, active string, tie bool) bool {
	if (a.Name == active) != (b.Name == active) {
		return a.Name == active
	}
	if a.Cooling != b.Cooling {
		return a.Cooling
	}
	if a.Cooling && a.CooldownRemainingMS != b.CooldownRemainingMS {
		return a.CooldownRemainingMS < b.CooldownRemainingMS
	}
	if a.LastUsedAt != b.LastUsedAt {
		return a.LastUsedAt > b.LastUsedAt
	}
	return tie
}

// CountPoolNodes 一次遍历计算各筛选分类总数。
func CountPoolNodes(nodes []NodeSnapshotView) PoolNodeCounts {
	var counts PoolNodeCounts
	for i := range nodes {
		counts.add(&nodes[i])
	}
	return counts
}

func (counts *PoolNodeCounts) add(n *NodeSnapshotView) {
	counts.All++
	if n.Blocked {
		counts.Blocked++
	}
	if n.Cooling {
		counts.Cooling++
	}
	if matchesPoolFilter(n, "healthy") {
		counts.Healthy++
	}
	if n.Uses > 0 {
		counts.Used++
	}
}

// PaginatePoolNodes 对节点切片执行边界保护的分页切片。
func PaginatePoolNodes(nodes []NodeSnapshotView, page int, pageSize int) ([]NodeSnapshotView, PoolPagination) {
	start, end, pagination := poolPage(len(nodes), page, pageSize)
	return append([]NodeSnapshotView{}, nodes[start:end]...), pagination
}

func poolPage(total, page, pageSize int) (int, int, PoolPagination) {
	size := pageSize
	if size <= 0 {
		size = 50
	}
	if size > 500 {
		size = 500
	}
	pageCount := 1
	if total > 0 {
		pageCount = (total + size - 1) / size
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	if safePage > pageCount {
		safePage = pageCount
	}
	start := (safePage - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	return start, end, PoolPagination{
		Page:      safePage,
		PageSize:  size,
		Total:     total,
		PageCount: pageCount,
	}
}

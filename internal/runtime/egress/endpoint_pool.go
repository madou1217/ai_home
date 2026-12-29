package egress

import (
	"context"
	"errors"
	"hash/fnv"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
	"github.com/madou1217/ai_home/internal/runtime/egresssource"
)

// EndpointPoolProxy 是“无内核直连池”选出的一个可直接使用的代理出口。
//
// 只有协议本身就能直接作为 URL 使用时才会出现在这里：HTTP(S)、SOCKS5/5h
// 与 AIH 管理的 SSH 环回隧道。加密订阅节点仍需要 mihomo/sing-box 等内核。
type EndpointPoolProxy struct {
	ProxyURL string
	NodeName string
	NodeID   string
	Identity string
	Protocol string
}

var endpointPoolCursor atomic.Uint64

// SelectEndpointPoolProxy 在不启动 mihomo 的前提下，按池绑定范围/策略选一个
// 可直接使用的 HTTP(S)/SOCKS/SSH 出口。
//
// 这覆盖“本机没有 mihomo”时的出口池能力；加密协议节点会被跳过并报告
// egress_pool_no_endpoint_nodes，而不是静默退回直连。
func SelectEndpointPoolProxy(
	ctx context.Context,
	aiHomeDir string,
	accountRef string,
	binding *agyegress.Binding,
) (*EndpointPoolProxy, error) {
	return selectEndpointPoolProxy(ctx, aiHomeDir, accountRef, "", binding, true, nil)
}

// SelectEndpointPoolProxyStable 用于展示：shared 策略不推进全局轮换游标。
func SelectEndpointPoolProxyStable(
	ctx context.Context,
	aiHomeDir string,
	accountRef string,
	binding *agyegress.Binding,
) (*EndpointPoolProxy, error) {
	return selectEndpointPoolProxy(ctx, aiHomeDir, accountRef, "", binding, false, nil)
}

func selectEndpointPoolProxy(
	ctx context.Context,
	aiHomeDir, accountRef, provider string,
	binding *agyegress.Binding,
	advance bool,
	pidAlive func(int) bool,
) (*EndpointPoolProxy, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(accountRef)
	if binding == nil || binding.Retired || binding.Mode != agyegress.ModePool || ref == "" {
		return nil, errors.New("egress_pool_binding_required")
	}
	// 探测和展示也会直接调用本选择器，不只经过 Manager / CLI。
	state, _ := ReadLivePoolState(aiHomeDir, pidAlive)
	if err := poolLaneDenial(state, ref); err != nil {
		return nil, err
	}
	account, found, err := ResolveAccount(ctx, aiHomeDir, ref)
	if err != nil || !found || strings.TrimSpace(account.Provider) == "" {
		return nil, errors.New("egress_pool_account_unavailable")
	}
	assignment, err := endpointAssignment(ctx, aiHomeDir, ref, binding)
	if err != nil {
		return nil, err
	}
	revision := egresssource.Read(aiHomeDir)
	candidates, err := endpointPoolCandidates(ctx, aiHomeDir, provider, account, assignment)
	if err != nil {
		return nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		return NodeEntityID(candidates[i]) < NodeEntityID(candidates[j])
	})
	start := int(hashAccountRef(ref) % uint32(len(candidates)))
	if assignment.Strategy == "shared" && advance {
		start = int((endpointPoolCursor.Add(1) - 1) % uint64(len(candidates)))
	}
	var lastErr error
	for offset := 0; offset < len(candidates); offset++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		node := candidates[(start+offset)%len(candidates)]
		proxyURL, buildErr := endpointPoolProxyURL(aiHomeDir, node)
		if buildErr != nil {
			lastErr = buildErr
			continue
		}
		// 读取目录和证据期间规划器可能刚刚发布了拒绝结果。
		state, _ := ReadLivePoolState(aiHomeDir, pidAlive)
		if err := poolLaneDenial(state, ref); err != nil {
			return nil, err
		}
		if revision != egresssource.Read(aiHomeDir) {
			return nil, errPoolGenerationChanged
		}
		return &EndpointPoolProxy{
			ProxyURL: proxyURL,
			NodeName: node.Name,
			NodeID:   NodeEntityID(node),
			Identity: NodeExitIdentity(node),
			Protocol: NormalizeProtocol(node.Protocol),
		}, nil
	}
	return nil, lastErr
}

// 绑定决定范围，分配投影补充 pool/group/pin；损坏的投影不能视作没有约束。
func endpointAssignment(ctx context.Context, home, ref string, binding *agyegress.Binding) (AccountEgressAssignment, error) {
	a, ok := AssignmentFromLegacyBinding(ref, *binding)
	if !ok {
		return AccountEgressAssignment{}, errors.New("egress_pool_binding_required")
	}
	a.Scope.Kind = strings.ToLower(strings.TrimSpace(a.Scope.Kind))
	if kind := strings.ToLower(strings.TrimSpace(binding.PoolScopeKind)); (kind != "" && a.Scope.Kind != kind) || a.Scope.Kind == "" {
		return AccountEgressAssignment{}, errors.New("egress_pool_scope_invalid")
	}
	var raw map[string]any
	found, err := readJSONKV(ctx, home, entityAssignmentPrefix+ref, &raw)
	if err != nil {
		return AccountEgressAssignment{}, errors.New("egress_pool_assignment_read_failed")
	}
	if !found {
		return a, nil
	}
	projection, err := NormalizeAccountEgressAssignmentFromMap(raw)
	if err != nil || projection.AccountRef != ref {
		return AccountEgressAssignment{}, errors.New("egress_pool_assignment_invalid")
	}
	return withConstraints(a, projection), nil
}

func endpointPoolCandidates(ctx context.Context, home, provider string, account AccountRecord, a AccountEgressAssignment) ([]ProxyNode, error) {
	data, err := ReadProxyPoolData(home)
	if err != nil {
		return nil, errors.New("egress_pool_nodes_read_failed")
	}
	usable := usablePoolNodes(data)
	if len(usable) == 0 {
		return nil, errors.New("egress_pool_no_endpoint_nodes")
	}
	var policy NodePolicy
	if _, err := readJSONKV(ctx, home, PolicyKey, &policy); err != nil {
		return nil, errors.New("egress_pool_policy_read_failed")
	}
	policy = NormalizeNodePolicy(policy)
	// 保留全部源节点做旧引用消歧：同端点的另一个节点即使已停用、冷却或协议不符，
	// 也不能把原来有歧义的白名单变成对剩余节点的授权。展示名不能用作索引。
	entries := make([]RuntimeNodeEntry, 0, len(data.Nodes))
	for _, node := range data.Nodes {
		entries = append(entries, runtimeEntryFromProxy(NodeEntityID(node), node, true))
	}
	ledger := LoadNodeHealthLedger(home, nil)
	ledger.BindNamedEntries(entries)
	snapshots, _ := ledger.Snapshot(nil)
	groups := readAggregatorCatalogGroups(home, data, usable)
	nodes := plannerNodes(snapshots, groups)
	membership := planMembership(ctx, PlanInput{AIHomeDir: home, Nodes: nodes, Catalog: groups, Assignments: []AccountEgressAssignment{a}})
	allowed := membership.allowed(a.Scope, a.PoolID, a.PoolGroupID, a.PinnedNodeID)
	if allowed != nil && len(allowed) == 0 {
		return nil, errors.New("egress_pool_scope_empty")
	}
	candidates := make([]ProxyNode, 0, len(usable))
	inScope := make([]PlannerNode, 0, len(usable))
	slowCandidates := make([]ProxyNode, 0, len(usable))
	slowInScope := make([]PlannerNode, 0, len(usable))
	for _, node := range usable {
		id := NodeEntityID(node)
		if _, ok := allowed[id]; allowed != nil && !ok {
			continue
		}
		i, ok := membership.nodes.byID[id]
		if !ok || !endpointPoolEligible(node) || snapshots[i].Cooling || !endpointSupportsProviders(node, account.Provider, provider) {
			continue
		}
		entry := entries[i]
		// 无内核也要执行手动、不可达与延迟拦截。可用的更新核心探测优先于库探测。
		decision := decideRuntimeNode(policy, entry, entry.LibraryProbe)
		if probe := snapshots[i].Probe; probe != nil && probe.Source == "core" && (entry.LibraryProbe == nil || probe.At >= entry.LibraryProbe.At) {
			decision = decideRuntimeNode(policy, entry, probe)
		}
		if decision.Status == "blocked" {
			if decision.Reason == BlockReasonSlow {
				slowCandidates = append(slowCandidates, node)
				slowInScope = append(slowInScope, nodes[i])
			}
			continue
		}
		candidates = append(candidates, node)
		inScope = append(inScope, nodes[i])
	}
	if len(candidates) == 0 && len(slowCandidates) > 0 {
		candidates = slowCandidates
		inScope = slowInScope
	}
	if len(candidates) == 0 {
		return nil, errors.New("egress_pool_no_endpoint_nodes")
	}
	dc, err := endpointDecisionContext(ctx, home, account)
	if err != nil {
		return nil, err
	}
	resolveDecisionNodeRefs(dc, membership.nodes)
	verdicts := EvaluateNodesForUpstream(dc, dc.Upstream, account.Provider, a.AccountRef, inScope, currentUnixMS())
	result := candidates[:0]
	pending := false
	for _, node := range candidates {
		v, ok := verdicts[NodeEntityID(node)]
		if v.GeoPending {
			pending = true
		} else if ok && v.Status != "denied" {
			result = append(result, node)
		}
	}
	if len(result) == 0 {
		if pending {
			return nil, errors.New("egress_pool_geo_pending")
		}
		return nil, errors.New("egress_region_denied_all_nodes")
	}
	return result, nil
}

// 账号决定上游，启动器还可能进一步收窄协议。只校验无凭据的地址，实际拨号仍
// 使用节点自带的认证信息；受管 SSH 的本地端点始终为 HTTP。
func endpointSupportsProviders(node ProxyNode, accountProvider, provider string) bool {
	scheme := NormalizeProtocol(node.Protocol)
	if node.managedVerified {
		scheme = "http"
	}
	address := scheme + "://" + net.JoinHostPort(NormalizeServer(node.Server), strconv.Itoa(node.Port))
	return agyegress.ProxyURLIssueForProvider(address, accountProvider) == "" &&
		(provider == "" || agyegress.ProxyURLIssueForProvider(address, provider) == "")
}

// 端点池没有后续内核规划来纠正读取失败，不能把策略/证据读取错误降级为空规则。
func endpointDecisionContext(ctx context.Context, home string, account AccountRecord) (*UpstreamDecisionContext, error) {
	overrides, err := readServerUpstreamOverrides(ctx, home)
	if err != nil {
		return nil, errors.New("egress_pool_server_config_read_failed")
	}
	upstream := ResolveAccountUpstream(overrides, account)
	if upstream == nil {
		return nil, errors.New("egress_pool_upstream_unknown")
	}
	snapshot := loadUpstreamSnapshot(ctx, home, []*UpstreamInfo{upstream}, nil)
	if reason := snapshot.problem(upstream, account.AccountRef); reason != "" {
		return nil, errors.New(reason)
	}
	return snapshot.decision(upstream), nil
}

// EndpointPoolNodeCount 返回可直连的池节点数（忽略账号范围）。
func EndpointPoolNodeCount(aiHomeDir string) int {
	catalog, err := ReadEgressPoolCatalog(aiHomeDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, node := range catalog.Nodes {
		if endpointPoolEligible(node) {
			count++
		}
	}
	return count
}

func endpointPoolEligible(node ProxyNode) bool {
	if !IsUsableNode(node) || IsInformationalNode(node.Name) {
		return false
	}
	if available, ok := node.Raw["available"].(bool); ok && !available {
		return false
	}
	if lifecycle := strings.ToLower(stringField(node.Raw["lifecycle"])); lifecycle != "" && lifecycle != "ready" {
		return false
	}
	if node.Raw["managedBy"] == "sshproxy" {
		return node.managedVerified
	}
	switch NormalizeProtocol(node.Protocol) {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func endpointPoolProxyURL(aiHomeDir string, node ProxyNode) (string, error) {
	if node.Raw["managedBy"] == "sshproxy" {
		proxyURL, err := ManagedSSHProxyURL(aiHomeDir, node.ID)
		if err != nil {
			return "", err
		}
		return proxyURL, nil
	}
	scheme := NormalizeProtocol(node.Protocol)
	if scheme != "http" && scheme != "https" && scheme != "socks5" && scheme != "socks5h" {
		return "", errors.New("egress_pool_endpoint_protocol_unsupported")
	}
	server := NormalizeServer(node.Server)
	if server == "" || node.Port <= 0 {
		return "", errors.New("egress_pool_endpoint_invalid")
	}
	endpoint := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(server, strconv.Itoa(node.Port)),
	}
	if node.Username != "" || node.Password != "" {
		endpoint.User = url.UserPassword(node.Username, node.Password)
	}
	return endpoint.String(), nil
}

func hashAccountRef(accountRef string) uint32 {
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(strings.TrimSpace(accountRef)))
	return hasher.Sum32()
}

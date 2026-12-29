package egress

import (
	"errors"
	"strconv"
	"strings"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
)

// nodeIndex is local to one source generation. Names, positions and endpoints
// are not node IDs. An old endpoint reference can be upgraded only if unique.
type nodeIndex struct {
	byID    map[string]int
	aliases map[string]string
}

func newNodeIndex(size int) nodeIndex {
	return nodeIndex{make(map[string]int, size), make(map[string]string, size*2)}
}

func (ix nodeIndex) add(index int, id string, aliases ...string) {
	if id == "" {
		return
	}
	ix.byID[id] = index
	for _, alias := range aliases {
		if alias == "" {
			continue
		}
		if previous, ok := ix.aliases[alias]; ok && previous != id {
			ix.aliases[alias] = "" // ambiguous even if a third entry arrives
		} else {
			ix.aliases[alias] = id
		}
	}
}

func (ix nodeIndex) resolve(ref string) string {
	ref = strings.TrimSpace(ref)
	if _, ok := ix.byID[ref]; ok {
		return ref
	}
	if parts := strings.Split(ref, "|"); len(parts) == 3 {
		port, _ := strconv.Atoi(parts[2])
		return ix.aliases[BuildNodeEntityID(parts[0], parts[1], port)]
	}
	return ix.aliases[ref]
}

func (ix nodeIndex) ids(refs []string) map[string]struct{} {
	result := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if id := ix.resolve(ref); id != "" {
			result[id] = struct{}{}
		}
	}
	return result
}

func indexRuntimeNodes(entries []RuntimeNodeEntry) nodeIndex {
	ix := newNodeIndex(len(entries))
	for i, entry := range entries {
		ix.add(i, entry.NodeID, entry.Identity, BuildNodeEntityID(entry.Protocol, entry.Server, entry.Port))
		ix.add(i, entry.NodeID, entry.legacyIDs...)
	}
	return ix
}

// Restrict runtime aliases against the complete registry *before* excluding
// disabled subscriptions, unsupported protocols and stale controller tags.
// An old endpoint shared by two nodes cannot regain authority by disabling one.
func (ix nodeIndex) restrictTo(source nodeIndex) {
	if source.byID == nil {
		return
	}
	for alias, id := range ix.aliases {
		if source.resolve(alias) != id {
			ix.aliases[alias] = ""
		}
	}
}

func canonicalScopeNodes(entries []RuntimeNodeEntry, refs []string) map[string]struct{} {
	return indexRuntimeNodes(entries).ids(refs)
}

func indexSourceNodes(nodes []ProxyNode) nodeIndex {
	ix := newNodeIndex(len(nodes))
	for i, n := range nodes {
		ix.add(i, NodeEntityID(n), NodeExitIdentity(n), BuildExitIdentity(n.Protocol, n.Server, n.Port), BuildNodeEntityID(n.Protocol, n.Server, n.Port))
		ix.add(i, NodeEntityID(n), n.legacyIDs()...)
	}
	return ix
}

// Manual policy follows the node across address changes. Legacy disables still
// cover the original endpoint, including otherwise ambiguous credentials.
func decideRuntimeNode(policy NodePolicy, entry RuntimeNodeEntry, probe *ProbeFact) NodeDecision {
	if !entry.Enabled {
		return NodeDecision{Status: "blocked", Reason: "node_disabled", Detail: "来源已停用或节点已移除"}
	}
	if len(policy.Disabled) != 0 {
		if _, ok := policy.Disabled[entry.NodeID]; !ok {
			for _, ref := range entry.policyAliases() {
				if _, ok := policy.Disabled[ref]; ok && ref != "" {
					return DecideNode(policy, ref, probe)
				}
			}
		}
	}
	return DecideNode(policy, entry.NodeID, probe)
}

func (entry RuntimeNodeEntry) policyAliases() []string {
	refs := []string{entry.Identity, BuildNodeEntityID(entry.Protocol, entry.Server, entry.Port)}
	if strings.HasPrefix(entry.NodeID, "ssh:") {
		refs = append(refs, BuildExitIdentity(entry.Protocol, entry.Server, entry.Port))
	}
	return refs
}

// Task leases use the same deny policy as the account lanes. A stale runtime
// tag or a previous endpoint's probe must never override the current source.
func (m *Manager) TaskNodeBlocked(policy NodePolicy, node ProxyNode) bool {
	entry := runtimeEntryFromProxy(node.ID, node, true)
	probe := entry.LibraryProbe
	if m != nil && m.health != nil {
		ledger := m.health
		ledger.mu.Lock()
		if stats := ledger.byIdentity[entry.NodeID]; stats != nil && stats.Endpoint == entry.Identity {
			now := ledger.now()
			if (stats.CooldownKind != legacyIPBlockedKind && stats.CooldownUntil > now) || stats.TaskCooldownUntil > now {
				ledger.mu.Unlock()
				return true
			}
			if latest := entry.latestProbe(stats); latest != nil {
				fact := *latest
				probe = &fact
			}
		}
		ledger.mu.Unlock()
	}
	return decideRuntimeNode(policy, entry, probe).Status == "blocked"
}

func (n ProxyNode) legacyIDs() []string {
	values, _ := n.Raw["legacyNodeIds"].([]any)
	var ids []string
	for _, v := range values {
		if id := stringField(v); len(id) == 29 && strings.HasPrefix(id, "node_") {
			ids = append(ids, id)
		}
	}
	return ids
}

// Constraints contains the assignment-only values the legacy editor cannot set.
func (a AccountEgressAssignment) Constraints() agyegress.PoolConstraints {
	return agyegress.PoolConstraints{PoolID: a.PoolID, PoolGroupID: a.PoolGroupID, PinnedNodeID: a.PinnedNodeID, FallbackPolicy: a.FallbackPolicy}
}

// ResolvePoolReferences upgrades legacy references at both account write ports.
// Preserve missing source IDs but never redirect an ambiguous endpoint.
func (m *Manager) ResolvePoolReferences(a *AccountEgressAssignment) error {
	if a.Scope.Kind != "nodes" && a.PinnedNodeID == "" {
		return nil
	}
	data, err := ReadProxyPoolData(m.aiHomeDir)
	if err != nil {
		return errors.New("egress_pool_nodes_read_failed")
	}
	ix := indexSourceNodes(data.Nodes)
	resolve := func(ref string) (string, error) {
		if id := ix.resolve(ref); id != "" {
			return id, nil
		}
		if _, present := ix.aliases[ref]; present || strings.Contains(ref, "|") {
			return "", errors.New("egress_pool_node_ambiguous_or_missing")
		}
		return ref, nil
	}
	if a.PinnedNodeID != "" {
		if a.PinnedNodeID, err = resolve(a.PinnedNodeID); err != nil {
			return err
		}
	}
	seen := make(map[string]bool)
	ids := make([]string, 0, len(a.Scope.Nodes))
	for _, ref := range a.Scope.Nodes {
		id, err := resolve(ref)
		if err != nil {
			return err
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	a.Scope.Nodes = ids
	return nil
}

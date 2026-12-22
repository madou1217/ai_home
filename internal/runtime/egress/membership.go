package egress

import (
	"context"
	"strings"

	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
)

// One immutable lookup per plan; pool membership is only a set of node IDs.
// A nil set means unconstrained, a non-nil empty set means deny everything.
type nodeSet map[string]struct{}
type membershipIndex struct {
	directory   *poolDirectory
	nodes       nodeIndex
	groups      map[string]nodeSet
	pools       map[string]nodeSet
	poolGroups  map[string]nodeSet
	poolParents map[string]map[string]bool
}

func plannerNodes(snapshots []NodeSnapshotView, groups []CatalogGroup) []PlannerNode {
	byNode := make(map[string]map[string]bool)
	for _, g := range groups {
		for _, id := range g.Identities {
			if byNode[id] == nil {
				byNode[id] = map[string]bool{}
			}
			byNode[id][g.ID] = true
		}
	}
	result := make([]PlannerNode, 0, len(snapshots))
	for _, s := range snapshots {
		result = append(result, PlannerNode{manualOff: s.BlockedReason == BlockReasonManual, Name: s.Name, NodeID: s.NodeID, Identity: s.Identity, Label: s.Label, Geo: s.Geo, Groups: byNode[s.NodeID], legacyIDs: s.legacyIDs, legacyID: BuildNodeEntityID(s.Protocol, s.Server, s.Port)})
	}
	return result
}

func indexPlannerNodes(nodes []PlannerNode) nodeIndex {
	ix := newNodeIndex(len(nodes))
	for i, n := range nodes {
		ix.add(i, n.NodeID, n.Identity, n.legacyID)
		ix.add(i, n.NodeID, n.legacyIDs...)
	}
	return ix
}

func newMembershipIndex(nodes []PlannerNode, refs nodeIndex, catalog []CatalogGroup, pools []ProxyPoolEntity, groups []PoolGroupEntity) membershipIndex {
	if refs.byID == nil {
		refs = indexPlannerNodes(nodes)
	}
	ix := membershipIndex{nodes: refs, groups: make(map[string]nodeSet), pools: make(map[string]nodeSet), poolGroups: make(map[string]nodeSet), poolParents: make(map[string]map[string]bool)}
	// An explicit stored pool can shadow a generated ID. In that case a
	// group scope must not silently inherit the explicit pool's members.
	explicit := make(map[string]bool, len(pools))
	for _, p := range pools {
		explicit[p.PoolID] = true
	}
	ix.indexPools(nodes, catalog, pools, groups)
	for _, g := range catalog {
		// A disabled pool or profile cannot be re-enabled through a group selector.
		if members, ok := ix.pools[g.ID]; ok && !explicit[g.ID] {
			ix.groups[g.ID] = members
		}
	}
	return ix
}

func (ix membershipIndex) allowed(scope agyegress.PoolScope, poolID, groupID, pin string) nodeSet {
	var allowed nodeSet
	switch scope.Kind {
	case "all", "":
	case "nodes":
		allowed = ix.nodes.ids(scope.Nodes)
	case "groups":
		allowed = nodeSet{}
		for _, gid := range scope.Groups {
			for id := range ix.groups[gid] {
				allowed[id] = struct{}{}
			}
		}
	default:
		return nodeSet{}
	}
	var membership nodeSet
	if poolID != "" {
		if groupID != "" && !ix.poolParents[poolID][groupID] {
			return nodeSet{}
		}
		membership = ix.pools[poolID]
	} else if groupID != "" {
		membership = ix.poolGroups[groupID]
	}
	if poolID != "" || groupID != "" {
		if membership == nil {
			return nodeSet{}
		}
		if allowed == nil {
			allowed = membership
		} else {
			for id := range allowed {
				if _, ok := membership[id]; !ok {
					delete(allowed, id)
				}
			}
		}
	}
	if pin != "" {
		id := ix.nodes.resolve(pin)
		if _, ok := allowed[id]; id == "" || (allowed != nil && !ok) {
			return nodeSet{}
		}
		return nodeSet{id: {}}
	}
	return allowed
}

func planMembership(ctx context.Context, input PlanInput) membershipIndex {
	if input.membership != nil {
		return *input.membership
	}
	var pools []ProxyPoolEntity
	var groups []PoolGroupEntity
	for _, a := range input.Assignments {
		if a.Scope.Kind == "groups" || strings.TrimSpace(a.PoolID) != "" || strings.TrimSpace(a.PoolGroupID) != "" {
			store := NewEntityStore(input.AIHomeDir, nil)
			var err error
			pools, groups, err = store.readPoolEntities(ctx)
			if err != nil {
				return membershipIndex{nodes: indexPlannerNodes(input.Nodes)}
			}
			break
		}
	}
	return newMembershipIndex(input.Nodes, nodeIndex{}, input.Catalog, pools, groups)
}

// Account usage is historical. Overlay confirmed live lanes separately without
// recording a request or counting one account twice on the same node.
func projectLaneAccounts(snapshots []NodeSnapshotView, lanes []LaneView) {
	positions := make(map[string]int, len(snapshots))
	for i, n := range snapshots {
		positions[n.NodeID] = i
	}
	accounts := make(map[int]map[string]int)
	for _, lane := range lanes {
		i, ok := positions[lane.ActiveNodeID]
		if !ok || lane.ProxyURL == "" {
			continue
		}
		s := &snapshots[i]
		index := accounts[i]
		if index == nil {
			index = make(map[string]int, len(s.Accounts)+len(lane.Accounts))
			for j, account := range s.Accounts {
				index[account.AccountRef] = j
			}
			accounts[i] = index
		}
		for _, ref := range lane.Accounts {
			if j, found := index[ref]; found {
				s.Accounts[j].Active = true
			} else {
				index[ref] = len(s.Accounts)
				s.Accounts = append(s.Accounts, AccountUsageSummary{AccountRef: ref, Active: true})
			}
		}
	}
}

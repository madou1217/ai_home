package egress

import (
	"context"
	"strings"
)

// BuildResourceTreeView is the compatibility entry for callers without a live controller.
func BuildResourceTreeView(ctx context.Context, store *EntityStore, assignments []AccountEgressAssignment, snapshots []NodeSnapshotView) []ResourceGroupView {
	return resourceTree(ctx, store, &runtimeSnapshot{assignments: assignments, snapshots: snapshots, plannerNode: plannerNodes(snapshots, nil)})
}

// Read facts once, join memberships by ID, and project only safe fields.
// A profile's saved custom groups are also usable as pools. These are derived
// references, not a second copy of the subscription or account state.
func resourceTree(ctx context.Context, store *EntityStore, snap *runtimeSnapshot) []ResourceGroupView {
	var pools []ProxyPoolEntity
	var groups []PoolGroupEntity
	var persisted []NodeEntity
	if store != nil {
		pools = store.ListPools(ctx)
		groups = store.ListPoolGroups(ctx)
		persisted = store.ListNodes(ctx)
	}
	snapshots := snap.snapshots
	nodes := entitiesFromSnapshots(snapshots)
	ix := newMembershipIndex(snap.plannerNode, snap.refs, snap.catalog, pools, groups)
	byID := make(map[string]NodeEntity, len(nodes))
	for _, n := range nodes {
		if !snap.ready {
			n.RuntimeName = ""
			n.Lifecycle = "configured"
		}
		byID[n.NodeID] = n
	}
	if len(snapshots) == 0 {
		ix.nodes = newNodeIndex(len(persisted)) // don't mutate the ledger's shared snapshot
	}
	for _, n := range persisted {
		if id := ix.nodes.resolve(n.NodeID); id != "" {
			current := byID[id]
			current.Tags = n.Tags
			current.Source = n.Source
			byID[id] = current
		} else if len(snapshots) == 0 && store != nil {
			// A migration-only record is not proof of a running node.
			n.RuntimeName = ""
			n.Lifecycle = "unavailable"
			byID[n.NodeID] = n
			nodes = append(nodes, n)
			ix.nodes.add(len(nodes)-1, n.NodeID, n.ExitIdentity)
		}
	}
	if len(pools) == 0 {
		ids := make([]string, 0, len(nodes))
		for _, n := range nodes {
			ids = append(ids, n.NodeID)
		}
		pools = []ProxyPoolEntity{{PoolID: "default", PoolGroupID: "default", Name: "出口池", NodeIDs: ids, Enabled: true}}
	}
	pools = appendCatalogPools(pools, snap.catalog)
	// Count distinct pool memberships once. Assignments are unique by account;
	// use their effective scope, not every member of every pool.
	counts := make(map[string]*ResourceReferenceCounts, len(nodes))
	for _, n := range nodes {
		counts[n.NodeID] = &ResourceReferenceCounts{}
	}
	seenAccounts := make(map[string]bool)
	all := 0
	for _, a := range snap.assignments {
		if a.AccountRef == "" || seenAccounts[a.AccountRef] {
			continue
		}
		seenAccounts[a.AccountRef] = true
		allowed := ix.allowed(a.Scope, a.PoolID, a.PoolGroupID, a.PinnedNodeID)
		if allowed == nil {
			all++
			continue
		}
		for id := range allowed {
			if count := counts[id]; count != nil {
				count.Accounts++
			}
		}
	}
	for _, count := range counts {
		count.Accounts += all
	}
	if snap.state != nil && snap.ready && store != nil {
		byURL := make(map[string]string, len(snap.lanes))
		for _, lane := range snap.lanes {
			if lane.ProxyURL != "" {
				byURL[lane.ProxyURL] = lane.ActiveNodeID
			}
		}
		for ref, urls := range snap.state.SessionLanes {
			for _, lease := range DescribeSessionLeases(store.aiHomeDir, ref, len(urls), nil) {
				if lease.Alive {
					if count := counts[byURL[urls[lease.Slot]]]; count != nil {
						count.Sessions++
					}
				}
			}
		}
	}
	health, policy := deriveSharedHealthAndPolicy(snapshots)
	rowFor := func(id string) ResourceNodeView {
		row := safeResourceNodeView(byID[id])
		row.RuntimeName = byID[id].RuntimeName
		row.ReferenceCounts = counts[id]
		row.NodeHealth = health[id]
		row.NodePolicy = policy[id]
		return row
	}
	byPool := make(map[string]ResourcePoolView, len(pools))
	groupIndex := make(map[string]int, len(groups))
	for i, g := range groups {
		groupIndex[g.PoolGroupID] = i
	}
	for _, p := range pools {
		if _, exists := byPool[p.PoolID]; exists {
			continue
		}
		view := ResourcePoolView{PoolID: p.PoolID, PoolGroupID: p.PoolGroupID, Name: firstNonEmpty(p.Name, p.PoolID), SelectionModeDefault: p.SelectionModeDefault, RotationPolicy: p.RotationPolicy, HealthPolicy: p.HealthPolicy, UpstreamCompatibilityPolicy: p.UpstreamCompatibilityPolicy, Enabled: p.Enabled, Nodes: []ResourceNodeView{}}
		seen := make(map[string]bool, len(p.NodeIDs))
		for _, ref := range p.NodeIDs {
			id := ix.nodes.resolve(ref)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			counts[id].Pools++
			row := rowFor(id)
			row.Membership = &ResourceMembership{PoolID: p.PoolID, NodeID: id, Enabled: p.Enabled}
			view.Nodes = append(view.Nodes, row)
		}
		byPool[p.PoolID] = view
		gid := p.PoolGroupID
		if gid == "" {
			continue
		}
		i, ok := groupIndex[gid]
		if !ok {
			name := gid
			for _, cg := range snap.catalog {
				if cg.ProfileID == gid {
					name = cg.ProfileName
					break
				}
			}
			i = len(groups)
			groupIndex[gid] = i
			groups = append(groups, PoolGroupEntity{PoolGroupID: gid, Name: name, Enabled: true})
		}
		groups[i].PoolIDs = append(groups[i].PoolIDs, p.PoolID)
	}
	result := make([]ResourceGroupView, 0, len(groups)+2)
	assigned := make(map[string]bool, len(pools))
	for _, g := range groups {
		view := ResourceGroupView{PoolGroupID: g.PoolGroupID, Name: firstNonEmpty(g.Name, g.PoolGroupID), Description: g.Description, Enabled: g.Enabled, Pools: []ResourcePoolView{}}
		seen := map[string]bool{}
		for _, id := range g.PoolIDs {
			if p, ok := byPool[id]; ok && !seen[id] {
				view.Pools = append(view.Pools, p)
				seen[id] = true
				assigned[id] = true
			}
		}
		result = append(result, view)
	}
	var other []ResourcePoolView
	for _, p := range pools {
		if !assigned[p.PoolID] {
			other = append(other, byPool[p.PoolID])
		}
	}
	if len(other) > 0 {
		result = append(result, ResourceGroupView{PoolGroupID: "ungrouped", Name: "未分组池", Enabled: true, Pools: other})
	}
	var unassigned []ResourceNodeView
	for _, n := range nodes {
		if counts[n.NodeID].Pools == 0 {
			unassigned = append(unassigned, rowFor(n.NodeID))
		}
	}
	if len(unassigned) > 0 {
		result = append(result, ResourceGroupView{PoolGroupID: "unassigned", Name: "未分配节点", Enabled: true, Pools: []ResourcePoolView{{PoolID: "unassigned", PoolGroupID: "unassigned", Name: "未分配节点", Enabled: true, Nodes: unassigned}}})
	}
	return result
}

func appendCatalogPools(pools []ProxyPoolEntity, catalog []CatalogGroup) []ProxyPoolEntity {
	seen := make(map[string]bool, len(pools))
	for _, p := range pools {
		seen[p.PoolID] = true
	}
	for _, g := range catalog {
		if !seen[g.ID] {
			pools = append(pools, ProxyPoolEntity{PoolID: g.ID, PoolGroupID: g.ProfileID, Name: g.Name, NodeIDs: g.Identities, Enabled: true})
			seen[g.ID] = true
		}
	}
	return pools
}

func entitiesFromSnapshots(snapshots []NodeSnapshotView) []NodeEntity {
	out := make([]NodeEntity, 0, len(snapshots))
	for _, s := range snapshots {
		id := strings.TrimSpace(s.NodeID)
		if id == "" {
			id = BuildNodeEntityID(s.Protocol, s.Server, s.Port)
		}
		if id == "" {
			continue
		}
		var loc map[string]any
		if s.CountryCode != "" {
			loc = map[string]any{
				"countryCode": s.CountryCode,
				"countryFlag": s.CountryFlag,
			}
		}
		name := firstNonEmpty(s.Label, s.Name, id, s.Identity)
		out = append(out, NodeEntity{
			NodeID:       id,
			Name:         name,
			RuntimeName:  s.Name,
			Protocol:     s.Protocol,
			Server:       s.Server,
			Port:         s.Port,
			ExitIdentity: firstNonEmpty(s.Identity, BuildExitIdentity(s.Protocol, s.Server, s.Port)),
			Location:     loc,
			Lifecycle:    "active",
		})
	}
	return out
}

func deriveSharedHealthAndPolicy(
	snapshots []NodeSnapshotView,
) (map[string]map[string]any, map[string]map[string]any) {
	healthMap := make(map[string]map[string]any, len(snapshots))
	policyMap := make(map[string]map[string]any)
	for _, s := range snapshots {
		id := s.NodeID
		if id == "" {
			continue
		}
		status := "unknown"
		switch {
		case s.Blocked:
			status = "blocked"
		case s.Cooling:
			status = "cooling"
		case s.Probe != nil && !s.Probe.OK:
			status = "unreachable"
		case s.Probe != nil && s.Probe.OK:
			status = "healthy"
		}
		h := map[string]any{"status": status}
		if s.Probe != nil {
			h["latencyMs"] = s.Probe.LatencyMS
			h["at"] = s.Probe.At
		}
		healthMap[id] = h
		if s.Blocked {
			policyMap[id] = map[string]any{
				"disabled": true,
				"reason":   firstNonEmpty(s.BlockedReason, s.BlockedDetail),
			}
		}
	}
	return healthMap, policyMap
}

func safeResourceNodeView(n NodeEntity) ResourceNodeView {
	return ResourceNodeView{
		NodeID:       n.NodeID,
		Name:         n.Name,
		Protocol:     n.Protocol,
		Server:       n.Server,
		Port:         n.Port,
		ExitIdentity: n.ExitIdentity,
		Location:     n.Location,
		Source:       n.Source,
		Lifecycle:    n.Lifecycle,
		Tags:         n.Tags,
	}
}

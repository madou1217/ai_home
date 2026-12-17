package egress

import (
	"context"
	"strings"
)

// BuildResourceTreeView is the compatibility entry for callers without a live controller.
func BuildResourceTreeView(ctx context.Context, store *EntityStore, assignments []AccountEgressAssignment, snapshots []NodeSnapshotView) []ResourceGroupView {
	return resourceTree(ctx, store, &runtimeSnapshot{assignments: assignments, snapshots: snapshots})
}

// Build the flat resource projection once. Only tree/list endpoints expand
// the edges, never node details or the paginated picker.
type resourceProjection struct {
	directory  *poolDirectory
	rows       map[string]ResourceNodeView
	unassigned []string
}

func resourceTree(ctx context.Context, store *EntityStore, snap *runtimeSnapshot) []ResourceGroupView {
	r := projectResources(ctx, store, snap)
	if r == nil {
		return []ResourceGroupView{}
	}
	return r.tree()
}

func projectResources(ctx context.Context, store *EntityStore, snap *runtimeSnapshot) *resourceProjection {
	var persisted []NodeEntity
	if store != nil {
		persisted = store.ListNodes(ctx)
	}
	snapshots := snap.snapshots
	nodes := entitiesFromSnapshots(snapshots)
	ix := snap.membership
	if ix.directory == nil || (len(snapshots) == 0 && len(persisted) != 0) {
		// Compatibility entry point and migration-only records. Never add such
		// records to a live controller index or make them routable.
		var pools []ProxyPoolEntity
		var groups []PoolGroupEntity
		if store != nil {
			var err error
			pools, groups, err = store.readPoolEntities(ctx)
			if err != nil {
				return nil
			}
		}
		if len(snapshots) == 0 {
			nodes = persisted
		}
		pn := make([]PlannerNode, len(nodes))
		for i, n := range nodes {
			pn[i] = PlannerNode{NodeID: n.NodeID, Identity: n.ExitIdentity, legacyID: BuildNodeEntityID(n.Protocol, n.Server, n.Port)}
		}
		ix = newMembershipIndex(pn, nodeIndex{}, snap.catalog, pools, groups)
	}
	r := &resourceProjection{directory: ix.directory, rows: make(map[string]ResourceNodeView, len(nodes))}
	counts := make(map[string]*ResourceReferenceCounts, len(nodes))
	for _, n := range nodes {
		counts[n.NodeID] = &ResourceReferenceCounts{Pools: len(ix.directory.byNode[n.NodeID])}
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
				if lease.Alive && lease.Slot >= 0 && lease.Slot < len(urls) {
					if count := counts[byURL[urls[lease.Slot]]]; count != nil {
						count.Sessions++
					}
				}
			}
		}
	}
	health, policy := deriveSharedHealthAndPolicy(snapshots)
	for _, n := range nodes {
		id := n.NodeID
		row := safeResourceNodeView(n)
		if snap.ready {
			row.RuntimeName = n.RuntimeName
		} else if len(snapshots) == 0 {
			row.Lifecycle = "unavailable"
		} else {
			row.Lifecycle = "configured"
		}
		row.ReferenceCounts = counts[id]
		row.NodeHealth = health[id]
		row.NodePolicy = policy[id]
		r.rows[id] = row
		if counts[id].Pools == 0 {
			r.unassigned = append(r.unassigned, id)
		}
	}
	for _, n := range persisted {
		if id := ix.nodes.resolve(n.NodeID); id != "" {
			row := r.rows[id]
			row.Tags = n.Tags
			row.Source = n.Source
			r.rows[id] = row
		}
	}
	return r
}

func (r *resourceProjection) node(id string) (*ResourceNodeView, bool) {
	row, ok := r.rows[id]
	if !ok {
		return nil, false
	}
	row.PoolIDs = r.directory.byNode[id]
	if len(row.PoolIDs) == 1 {
		pid := row.PoolIDs[0]
		row.Membership = &ResourceMembership{PoolID: pid, NodeID: id, Enabled: r.directory.summaries[r.directory.byPool[pid]].Enabled}
	}
	return &row, true
}

func (r *resourceProjection) pool(id string) (*ResourcePoolView, bool) {
	var p ProxyPoolEntity
	if i, ok := r.directory.byPool[id]; ok {
		p = r.directory.pools[i]
	} else if id == "unassigned" && len(r.unassigned) != 0 {
		p = ProxyPoolEntity{PoolID: id, PoolGroupID: id, Name: "未分配节点", Enabled: true, NodeIDs: r.unassigned}
	} else {
		return nil, false
	}
	view := &ResourcePoolView{
		PoolID: p.PoolID, PoolGroupID: p.PoolGroupID, Name: p.Name, Enabled: p.Enabled,
		SelectionModeDefault: p.SelectionModeDefault, RotationPolicy: p.RotationPolicy,
		HealthPolicy: p.HealthPolicy, UpstreamCompatibilityPolicy: p.UpstreamCompatibilityPolicy,
		NodeIDs: p.NodeIDs, Nodes: make([]ResourceNodeView, 0, len(p.NodeIDs)),
	}
	for _, nodeID := range p.NodeIDs {
		row := r.rows[nodeID]
		if i, ok := r.directory.byPool[id]; ok {
			row.Membership = &ResourceMembership{PoolID: id, NodeID: nodeID, Enabled: r.directory.summaries[i].Enabled}
		}
		view.Nodes = append(view.Nodes, row)
	}
	return view, true
}

func (r *resourceProjection) tree() []ResourceGroupView {
	d := r.directory
	byPool := make(map[string]*ResourcePoolView, len(d.pools))
	result := make([]ResourceGroupView, 0, len(d.groups)+2)
	for _, g := range d.groups {
		view := ResourceGroupView{PoolGroupID: g.PoolGroupID, Name: firstNonEmpty(g.Name, g.PoolGroupID), Description: g.Description, Enabled: g.Enabled, PoolIDs: append([]string{}, g.PoolIDs...), Pools: []ResourcePoolView{}}
		for _, id := range g.PoolIDs {
			if byPool[id] == nil {
				byPool[id], _ = r.pool(id)
			}
			view.Pools = append(view.Pools, *byPool[id])
		}
		result = append(result, view)
	}
	other := ResourceGroupView{PoolGroupID: "ungrouped", Name: "未分组池", Enabled: true}
	for _, p := range d.pools {
		if byPool[p.PoolID] == nil {
			pool, _ := r.pool(p.PoolID)
			other.PoolIDs = append(other.PoolIDs, p.PoolID)
			other.Pools = append(other.Pools, *pool)
		}
	}
	if len(other.Pools) > 0 {
		result = append(result, other)
	}
	if _, exists := d.byPool["unassigned"]; !exists && len(r.unassigned) > 0 {
		pool, _ := r.pool("unassigned")
		result = append(result, ResourceGroupView{PoolGroupID: pool.PoolGroupID, Name: pool.Name, Enabled: true, PoolIDs: []string{pool.PoolID}, Pools: []ResourcePoolView{*pool}})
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

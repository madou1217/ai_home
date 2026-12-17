package egress

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

// PoolSummary is a picker option, never a second copy of its nodes.
type PoolSummary struct {
	PoolID      string `json:"poolId"`
	Name        string `json:"name"`
	PoolGroupID string `json:"poolGroupId"`
	GroupName   string `json:"groupName"`
	Enabled     bool   `json:"enabled"`
	NodeCount   int    `json:"nodeCount"`
}

// The two kinds of records share a prefix. Read them in a single SQLite
// snapshot; unreadable stored constraints must not imply a default all-pool.
func (s *EntityStore) readPoolEntities(ctx context.Context) ([]ProxyPoolEntity, []PoolGroupEntity, error) {
	kv, err := readKVPrefix(ctx, s.aiHomeDir, "egress:entity:pool")
	if err != nil {
		return nil, nil, errors.New("egress_pool_membership_read_failed")
	}
	var pools []ProxyPoolEntity
	var groups []PoolGroupEntity
	for key, val := range kv {
		if !strings.HasPrefix(key, entityPoolPrefix) && !strings.HasPrefix(key, entityPoolGroupPrefix) {
			continue
		}
		var raw map[string]any
		if json.Unmarshal([]byte(val), &raw) != nil {
			return nil, nil, errors.New("egress_pool_membership_invalid")
		}
		if id, ok := strings.CutPrefix(key, entityPoolPrefix); ok {
			pool, err := NormalizeProxyPool(raw)
			if err != nil || pool.PoolID != id {
				return nil, nil, errors.New("egress_pool_entity_invalid")
			}
			pools = append(pools, pool)
		} else {
			group, err := NormalizePoolGroup(raw)
			if err != nil || group.PoolGroupID != strings.TrimPrefix(key, entityPoolGroupPrefix) {
				return nil, nil, errors.New("egress_pool_group_invalid")
			}
			groups = append(groups, group)
		}
	}
	sort.Slice(pools, func(i, j int) bool { return pools[i].PoolID < pools[j].PoolID })
	sort.Slice(groups, func(i, j int) bool { return groups[i].PoolGroupID < groups[j].PoolGroupID })
	return pools, groups, nil
}

// Display membership includes disabled pools. Routing consumes only the
// enabled subset in membershipIndex. Both share the very same canonical IDs.
type poolDirectory struct {
	pools     []ProxyPoolEntity
	groups    []PoolGroupEntity
	byPool    map[string]int
	byNode    map[string][]string
	summaries []PoolSummary
}

func (ix *membershipIndex) indexPools(nodes []PlannerNode, catalog []CatalogGroup, pools []ProxyPoolEntity, groups []PoolGroupEntity) {
	if len(pools) == 0 {
		ids := make([]string, 0, len(nodes))
		for _, n := range nodes {
			ids = append(ids, n.NodeID)
		}
		pools = []ProxyPoolEntity{{PoolID: "default", PoolGroupID: "default", Name: "出口池", Enabled: true, NodeIDs: ids}}
	}
	pools = appendCatalogPools(pools, catalog)
	d := &poolDirectory{byPool: make(map[string]int, len(pools)), byNode: make(map[string][]string, len(nodes))}
	ix.directory = d
	groupNames := map[string]string{"default": "默认分组"}
	for _, g := range catalog {
		groupNames[g.ProfileID] = g.ProfileName
	}
	groupIdx := make(map[string]int, len(groups))
	for _, g := range groups {
		groupIdx[g.PoolGroupID] = len(d.groups)
		g.PoolIDs = append([]string(nil), g.PoolIDs...)
		d.groups = append(d.groups, g)
	}
	for _, p := range pools {
		if _, exists := d.byPool[p.PoolID]; exists {
			continue
		}
		members := make(nodeSet, len(p.NodeIDs))
		ids := make([]string, 0, len(p.NodeIDs))
		for _, ref := range p.NodeIDs {
			id := ix.nodes.resolve(ref)
			if _, seen := members[id]; id == "" || seen {
				continue
			}
			members[id] = struct{}{}
			ids = append(ids, id)
			d.byNode[id] = append(d.byNode[id], p.PoolID)
		}
		p.NodeIDs = ids
		p.Name = firstNonEmpty(p.Name, p.PoolID)
		meta := PoolSummary{PoolID: p.PoolID, Name: p.Name, PoolGroupID: p.PoolGroupID, NodeCount: len(ids), Enabled: p.Enabled}
		if gid := p.PoolGroupID; gid != "" {
			i, ok := groupIdx[gid]
			if !ok {
				i = len(d.groups)
				groupIdx[gid] = i
				d.groups = append(d.groups, PoolGroupEntity{PoolGroupID: gid, Name: firstNonEmpty(groupNames[gid], gid), Enabled: true})
			}
			g := &d.groups[i]
			g.PoolIDs = append(g.PoolIDs, p.PoolID)
			meta.GroupName = g.Name
			meta.Enabled = meta.Enabled && g.Enabled
		}
		d.byPool[p.PoolID] = len(d.pools)
		d.pools = append(d.pools, p)
		d.summaries = append(d.summaries, meta)
		if meta.Enabled {
			ix.pools[p.PoolID] = members
		}
	}
	for i := range d.groups {
		g := &d.groups[i]
		seen := make(map[string]bool, len(g.PoolIDs))
		ids := g.PoolIDs[:0]
		for _, id := range g.PoolIDs {
			if _, ok := d.byPool[id]; !ok || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
			members, ok := ix.pools[id]
			if !ok || !g.Enabled {
				continue
			}
			if ix.poolParents[id] == nil {
				ix.poolParents[id] = map[string]bool{}
			}
			ix.poolParents[id][g.PoolGroupID] = true
			// A single-pool group needs no second membership set.
			if len(g.PoolIDs) == 1 {
				ix.poolGroups[g.PoolGroupID] = members
				continue
			}
			if ix.poolGroups[g.PoolGroupID] == nil {
				ix.poolGroups[g.PoolGroupID] = make(nodeSet, len(members))
			}
			for nodeID := range members {
				ix.poolGroups[g.PoolGroupID][nodeID] = struct{}{}
			}
		}
		g.PoolIDs = ids
	}
}

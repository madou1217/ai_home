package subaggregator

import (
	"strings"
	"unicode/utf8"
)

// 仅兼容旧客户端的名称勾选。纯 ID 保存不读取节点库；未知的持久 ID 保留供用户修复。
func (s *Service) resolveProfileNodeRefs(groups []CustomGroup, before AggregatorProfile) error {
	hasNames := false
	for _, group := range groups {
		for _, id := range group.Nodes.NodeIDs {
			if transientNodeID.MatchString(id) {
				return errInvalid("invalid_persistent_node_id")
			}
		}
		for _, name := range group.Nodes.Names {
			if transientNodeID.MatchString(strings.TrimSpace(name)) {
				return errInvalid("invalid_persistent_node_id")
			}
			hasNames = true
		}
	}
	if !hasNames {
		return nil
	}
	pool, err := s.store.ReadProxyPool()
	if err != nil {
		return err
	}
	byName := legacyProfileNodeIDs(before, pool)
	for i := range groups {
		nodes := &groups[i].Nodes
		if len(nodes.Names) == 0 {
			continue
		}
		unresolved := nodes.Names[:0]
		for _, name := range nodes.Names {
			// normalizeCustomGroupsFromMapSlice 会截到 256 字符，不能把可能的截断前缀固化为 ID。
			if id := byName[name]; id != "" && utf8.RuneCountInString(name) < 256 {
				nodes.NodeIDs = append(nodes.NodeIDs, id)
			} else {
				unresolved = append(unresolved, name)
			}
		}
		nodes.Names = unresolved
		nodes.NodeIDs = uniqueNonEmpty(nodes.NodeIDs)
	}
	return nil
}

func legacyProfileNodeIDs(before AggregatorProfile, pool ProxyPoolStoreData) map[string]string {
	// 不能因当前订阅范围或去重规则遮住了另一个同 ID 节点就认为它唯一。
	counts := make(map[string]int, len(pool.Nodes))
	for _, node := range pool.Nodes {
		counts[DeterministicNodeID(node, node.Str("subscriptionId"))]++
	}
	ambiguous := make(map[string]bool)
	entries := selectAggregatedNodes(before, pool.Subscriptions, pool.Nodes, ambiguous).Entries
	byName := make(map[string]string, len(entries))
	// Surge 系清洗后同一个旧名称可能指向另一个节点，不能替它改绑。
	cleaned := make(map[string]int, len(entries))
	for _, entry := range entries {
		name := SanitizeSurgeName(entry.Name)
		if name == "" {
			name = "node"
		}
		if rendered := allocateUniqueName(name, cleaned); rendered != entry.Name {
			ambiguous[rendered] = true
		}
		if counts[entry.ID] == 1 && !transientNodeID.MatchString(entry.ID) {
			byName[entry.Name] = entry.ID
		}
	}
	for name := range ambiguous {
		delete(byName, name)
	}
	return byName
}

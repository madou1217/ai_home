package subaggregator

import (
	"crypto/sha256"
	"maps"
	"strings"
)

// Never derive new global IDs from provider-controlled names, IDs or endpoints:
// a replacement (or re-import after deletion) must not inherit a stale binding.
type reservedNodeIDs map[string]bool

func (ids reservedNodeIDs) allocate() string {
	for {
		id := GenerateRandomID("node")
		if !ids[id] {
			ids[id] = true
			return id
		}
	}
}

// Keep unique historical IDs, including the pre-registry fallback used by the
// planner. A colliding imported ID has no unambiguous owner: retire it instead
// of giving it to whichever subscription happens to sync first. Manual and
// managed IDs are not owned by the importer.
func prepareRegistry(nodes []ProxyNode) ([]ProxyNode, reservedNodeIDs, error) {
	pool := append([]ProxyNode(nil), nodes...)
	reserved := reservedNodeIDs{}
	counts, explicit := map[string]int{}, map[string]int{}
	hasKeyRefs := false
	for i, n := range nodes {
		if n == nil {
			continue
		}
		id := sourceNodeID(n)
		if id == "" || transientNodeID.MatchString(id) {
			n = maps.Clone(n)
			delete(n, "id")
			id = DeterministicNodeID(n, n.Str("subscriptionId"))
			n["id"] = id
		} else {
			explicit[id]++
			if n["id"] != id {
				n = maps.Clone(n)
				n["id"] = id
			}
		}
		pool[i] = n
		counts[id]++
		reserved[id] = true
		ref := chainRefOfNode(n)
		reserved[ref] = true
		hasKeyRefs = hasKeyRefs || len(ref) == 2*sha256.Size
	}
	refs := make(nodeReferences)
	for i, n := range pool {
		if n == nil {
			continue
		}
		id := n.Str("id")
		imported := n.Str("subscriptionId") != "" && n.Str("subscriptionId") != managedSSHSourceID
		derived := sourceNodeID(nodes[i]) != id
		conflict := (derived && counts[id] > 1) || (imported && explicit[id] > 1)
		if conflict || (imported && strings.HasPrefix(id, "ssh:")) {
			n = maps.Clone(n)
			n["sourceNodeId"] = previousSourceID(n)
			id = reserved.allocate()
			n["id"] = id
			delete(n, "legacyNodeIds")
		}
		pool[i] = n
		if hasKeyRefs {
			refs.add(id, id)
			refs.add(BuildProxyNodeConnectionKey(n), id)
		}
	}
	// Pin legacy connection-key chains to their *old* target before addresses
	// change. Do not reinterpret a dangling user chain as an upstream ID.
	for i, n := range pool {
		ref := chainRefOfNode(n)
		if ref == "" {
			continue
		}
		id, found := refs[ref]
		if counts[ref] > 1 || (found && id == "") {
			return nil, nil, errInvalid("invalid_proxy_chain_ambiguous")
		}
		if found && ref != id {
			pool[i] = maps.Clone(n)
			pool[i]["chain"] = id
		}
	}
	return pool, reserved, nil
}

// An empty value means multiple distinct nodes claim this reference.
type nodeReferences map[string]string

func (refs nodeReferences) add(ref, id string) {
	if ref == "" {
		return
	}
	if prev, ok := refs[ref]; ok && prev != id {
		id = ""
	}
	refs[ref] = id
}

func reconcileSubscriptionNodes(data *ProxyPoolStoreData, subID string, parsed []ProxyNode, syncedAt int64) (int, error) {
	if subID == "" || subID == managedSSHSourceID {
		return 0, errInvalid("invalid_subscription")
	}
	pool, reserved, err := prepareRegistry(data.Nodes)
	if err != nil {
		return 0, err
	}
	local := false
	for _, sub := range data.Subscriptions {
		if sub.ID == subID {
			local = sub.Kind == "local"
			break
		}
	}
	var old, next []*nodeCandidate
	for _, n := range pool {
		if n.Str("subscriptionId") == subID {
			hint := previousSourceID(n)
			if local && hint == "" {
				hint = n.Str("id")
			}
			old = append(old, candidate(n, hint))
		}
	}
	for _, raw := range parsed {
		if raw == nil {
			return 0, errInvalid("invalid_proxy_node")
		}
		node := raw.Clone()
		hint := sourceNodeID(raw)
		for _, field := range []string{"id", "sourceNodeId", "legacyNodeIds", "managedBy", "sshConnectionId", "runtimeVerified", "latencyMs", "latencyAt", "lastChecked"} {
			delete(node, field)
		}
		if hint != "" {
			node["sourceNodeId"] = hint
		}
		node["subscriptionId"] = subID
		next = append(next, candidate(node, hint))
	}
	matchSubscriptionNodes(old, next)
	refs := make(nodeReferences)
	var importedChains []ProxyNode
	for _, current := range next {
		node := current.node
		if current.match != nil {
			matched := current.match.node
			node["id"] = matched.Str("id")
			if chain := chainRefOfNode(matched); chain != "" {
				node["chain"] = chain
			}
			if current.key == current.match.key {
				for _, field := range []string{"latencyMs", "latencyAt", "lastChecked"} {
					if value, ok := matched[field]; ok {
						node[field] = value
					}
				}
			}
			preserveLegacyNodeAliases(node, matched)
		} else {
			node["id"] = reserved.allocate()
		}
		id := node.Str("id")
		refs.add(node.Str("sourceNodeId"), id)
		refs.add(current.key, id)
		refs.add(id, id)
		if chainRefOfNode(node) != "" && (current.match == nil || chainRefOfNode(current.match.node) == "") {
			importedChains = append(importedChains, node)
		}
	}
	// A downloaded chain can only name a unique node within this download.
	// Existing user-configured cross-source chains above retain their global IDs.
	for _, node := range importedChains {
		id, ok := refs[chainRefOfNode(node)]
		if !ok {
			return 0, errInvalid("invalid_proxy_chain_missing")
		}
		if id == "" {
			return 0, errInvalid("invalid_proxy_chain_ambiguous")
		}
		node["chain"] = id
	}
	nodes := replaceSubscriptionSlots(pool, subID, len(old), next)
	if len(importedChains) > 0 {
		byID := make(map[string]ProxyNode, len(nodes))
		for _, n := range nodes {
			byID[n.Str("id")] = n
		}
		for _, node := range importedChains {
			if _, code := walkRelayNodeChain(node, byID); code != "" {
				return 0, errInvalid(code)
			}
		}
	}
	data.Nodes = nodes
	for i := range data.Subscriptions {
		if data.Subscriptions[i].ID == subID {
			data.Subscriptions[i].NodeCount = len(next)
			data.Subscriptions[i].LastSyncedAt = &syncedAt
			break
		}
	}
	return len(next), nil
}

// Preserve the pool's source ordering (including interleaved manual nodes),
// while honoring the current provider order within this subscription.
func replaceSubscriptionSlots(pool []ProxyNode, subID string, remaining int, next []*nodeCandidate) []ProxyNode {
	out := make([]ProxyNode, 0, len(pool)-remaining+len(next))
	for _, node := range pool {
		if node.Str("subscriptionId") != subID {
			out = append(out, node)
			continue
		}
		remaining--
		for len(next) > 0 {
			out = append(out, next[0].node)
			next = next[1:]
			if remaining > 0 {
				break
			}
		}
	}
	for _, n := range next {
		out = append(out, n.node)
	}
	return out
}

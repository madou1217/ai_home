package subaggregator

import (
	"regexp"
	"strings"
)

var (
	generatedNodeID = regexp.MustCompile(`(?i)^node_[0-9a-f]{12}$`)
	transientNodeID = regexp.MustCompile(`(?i)^node-\d+$`)
)

// A source's ID is only a hint within that subscription. Never let an import
// choose an ID from the global registry (including IDs of deleted nodes).
type nodeCandidate struct {
	node                ProxyNode
	key, name, sourceID string
	match               *nodeCandidate
}

func sourceNodeID(n ProxyNode) string {
	switch n["id"].(type) {
	case string, float64, int, int64:
		return strings.TrimSpace(n.Str("id"))
	}
	return ""
}

func previousSourceID(n ProxyNode) string {
	if hint, ok := n["sourceNodeId"].(string); ok {
		return hint
	}
	// Older imports used an upstream ID verbatim or generated node_<12hex>.
	id := sourceNodeID(n)
	if generatedNodeID.MatchString(id) || transientNodeID.MatchString(id) {
		return ""
	}
	return id
}

func candidate(node ProxyNode, sourceID string) *nodeCandidate {
	name := strings.TrimSpace(node.Str("name"))
	if transientNodeID.MatchString(sourceID) {
		sourceID = ""
	}
	if transientNodeID.MatchString(name) {
		name = ""
	}
	return &nodeCandidate{node: node, key: BuildProxyNodeConnectionKey(node), name: name, sourceID: sourceID}
}

type nodeHints struct {
	byID, byName map[string]*nodeCandidate
}

// Count over the entire subscription, not just the remainder of an exact-key
// pass. Resolving one of two homonyms must not make the other one unique.
func indexHints(nodes []*nodeCandidate) nodeHints {
	h := nodeHints{make(map[string]*nodeCandidate), make(map[string]*nodeCandidate)}
	add := func(index map[string]*nodeCandidate, key string, n *nodeCandidate) {
		if key == "" {
			return
		}
		if _, seen := index[key]; seen {
			n = nil
		}
		index[key] = n
	}
	for _, n := range nodes {
		add(h.byID, n.sourceID, n)
		add(h.byName, n.name, n)
	}
	return h
}

// Both sides must be unique on the same hint. A conflicting unique name or
// upstream ID rules out a match even when the other hint agrees.
func (h nodeHints) lookup(n *nodeCandidate, incoming nodeHints) *nodeCandidate {
	var byID, byName *nodeCandidate
	if incoming.byID[n.sourceID] == n {
		byID = h.byID[n.sourceID]
	}
	if incoming.byName[n.name] == n {
		byName = h.byName[n.name]
	}
	if byID != nil {
		if byName != nil && byName != byID {
			return nil
		}
		return byID
	}
	if byName != nil && n.sourceID != "" && byName.sourceID != "" && n.sourceID != byName.sourceID {
		return nil
	}
	return byName
}

func matchSubscriptionNodes(old, next []*nodeCandidate) {
	// A unique, persistent source key survives a simultaneous rename/address
	// change and even a swap of two addresses. Never match across sources.
	previous, incoming := indexHints(old), indexHints(next)
	for _, n := range next {
		if n.sourceID == "" || incoming.byID[n.sourceID] != n {
			continue
		}
		if m := previous.byID[n.sourceID]; m != nil {
			n.match, m.match = m, n
		}
	}
	// Reserve every exact connection before considering address changes. Prefer
	// the same alias when several entries share one connection; FIFO breaks ties.
	type matchKey struct{ connection, sourceID, name string }
	matchExact := func(key func(*nodeCandidate) matchKey) {
		queues := make(map[matchKey][]*nodeCandidate)
		for _, n := range old {
			if n.match == nil {
				k := key(n)
				if k.connection != "" {
					queues[k] = append(queues[k], n)
				}
			}
		}
		for _, n := range next {
			if n.match != nil {
				continue
			}
			k := key(n)
			if q := queues[k]; len(q) > 0 {
				n.match, q[0].match = q[0], n
				queues[k] = q[1:]
			}
		}
	}
	matchExact(func(n *nodeCandidate) matchKey { return matchKey{n.key, n.sourceID, n.name} })
	matchExact(func(n *nodeCandidate) matchKey {
		if n.sourceID == "" {
			return matchKey{}
		}
		return matchKey{connection: n.key, sourceID: n.sourceID}
	})
	matchExact(func(n *nodeCandidate) matchKey { return matchKey{connection: n.key, name: n.name} })
	matchExact(func(n *nodeCandidate) matchKey { return matchKey{connection: n.key} })

	for _, n := range next {
		if n.match != nil {
			continue
		}
		m := previous.lookup(n, incoming)
		if m == nil || m.match != nil || incoming.lookup(m, previous) != n {
			continue
		}
		if NormalizeProtocolAlias(n.node.Str("protocol")) == NormalizeProtocolAlias(m.node.Str("protocol")) {
			n.match, m.match = m, n
		}
	}
}

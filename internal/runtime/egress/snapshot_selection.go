package egress

// Keep tag selection local to one snapshot. An index into the mutable ledger
// is invalid as soon as a concurrent refresh rebinds, even under reconcileMu.
type routeChoices struct {
	positions     map[string]int
	slowPositions map[string]int
	nodes         []NodeSnapshotView
}

func (n *NodeSnapshotView) routable() bool {
	return n.Enabled && !n.Blocked && !n.Cooling
}

func (n *NodeSnapshotView) slowOnlyBlocked() bool {
	return n.Enabled && !n.Cooling && n.Blocked && n.BlockedReason == BlockReasonSlow && n.Probe != nil && n.Probe.OK
}

// Overlay the global routing gate on this view only. Never store it as
// evidence for an upstream or promote an account verdict to global policy.
func (n *NodeSnapshotView) upstreamVerdict(v ExitVerdict) UpstreamVerdictView {
	if !n.routable() {
		source, detail := "policy", n.BlockedDetail
		if n.BlockedReason == BlockReasonManual {
			source = "manual"
		} else if !n.Blocked && n.Cooling {
			source, detail = "cooldown", "节点正在冷却，暂不参与调度"
		}
		return UpstreamVerdictView{Status: "denied", Source: source, Detail: detail}
	}
	if v.GeoPending {
		return UpstreamVerdictView{Status: "pending", Source: v.Source, Detail: "等待查询出口位置"}
	}
	if v.Status == "unknown" && n.Geo != nil && n.Geo.Country != "" {
		return UpstreamVerdictView{Status: "allowed", Source: "geo", Soft: true, Detail: "位置未命中拒绝规则（未实测）"}
	}
	return UpstreamVerdictView{Status: firstNonEmpty(v.Status, "unknown"), Source: firstNonEmpty(v.Source, "none"),
		Detail: v.Detail, RuleID: v.RuleID, Soft: v.Soft || (v.Evidence != nil && v.Evidence.Status == "reachable")}
}

func snapshotChoices(nodes []NodeSnapshotView) routeChoices {
	c := routeChoices{
		positions:     make(map[string]int, len(nodes)),
		slowPositions: make(map[string]int),
		nodes:         nodes,
	}
	for i := range nodes {
		n := &nodes[i]
		if n.routable() {
			c.positions[n.Name] = i
		} else if n.slowOnlyBlocked() {
			c.slowPositions[n.Name] = i
		}
	}
	return c
}

func (c routeChoices) available(name string) bool {
	_, ok := c.positions[name]
	return ok
}

func (c routeChoices) availableSlow(name string) bool {
	_, ok := c.slowPositions[name]
	return ok
}

// The plan's allowed tags are in registry order. Prefer the earlier node on
// ties even for sparse scopes and never fall back outside the allowlist.
func (c routeChoices) best(allowed []string, avoid map[string]bool, allowReuse bool) string {
	best, fallback := -1, -1
	consider := func(i int) {
		pick := &best
		if avoid[c.nodes[i].Name] {
			pick = &fallback
		}
		if *pick < 0 || c.nodes[i].score > c.nodes[*pick].score || (c.nodes[i].score == c.nodes[*pick].score && i < *pick) {
			*pick = i
		}
	}
	if allowed == nil {
		for _, i := range c.positions {
			consider(i)
		}
	} else {
		for _, name := range allowed {
			if i, ok := c.positions[name]; ok {
				consider(i)
			}
		}
	}
	if best < 0 && allowReuse {
		best = fallback
	}
	if best < 0 && allowed != nil {
		slowBest, slowFallback := -1, -1
		considerSlow := func(i int) {
			pick := &slowBest
			if avoid[c.nodes[i].Name] {
				pick = &slowFallback
			}
			lat := c.nodes[i].Probe.LatencyMS
			if *pick < 0 || lat < c.nodes[*pick].Probe.LatencyMS || (lat == c.nodes[*pick].Probe.LatencyMS && i < *pick) {
				*pick = i
			}
		}
		for _, name := range allowed {
			if i, ok := c.slowPositions[name]; ok {
				considerSlow(i)
			}
		}
		if slowBest < 0 && allowReuse {
			slowBest = slowFallback
		}
		best = slowBest
	}
	if best < 0 {
		return ""
	}
	return c.nodes[best].Name
}

func (c routeChoices) next(active string, allowed, avoid map[string]bool) string {
	from := -1
	for i := range c.nodes {
		if c.nodes[i].Name == active {
			from = i
			break
		}
	}
	fallback := ""
	for step := 1; step <= len(c.nodes); step++ {
		name := c.nodes[(from+step)%len(c.nodes)].Name
		if !c.available(name) || (allowed != nil && !allowed[name]) {
			continue
		}
		if !avoid[name] {
			return name
		}
		if fallback == "" {
			fallback = name
		}
	}
	return fallback
}

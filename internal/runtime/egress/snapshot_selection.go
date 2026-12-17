package egress

// Keep tag selection local to one snapshot. An index into the mutable ledger
// is invalid as soon as a concurrent refresh rebinds, even under reconcileMu.
type routeChoices struct {
	positions map[string]int
	nodes     []NodeSnapshotView
}

func snapshotChoices(nodes []NodeSnapshotView) routeChoices {
	c := routeChoices{positions: make(map[string]int, len(nodes)), nodes: nodes}
	for i := range nodes {
		n := &nodes[i]
		if n.Enabled && !n.Blocked && !n.Cooling {
			c.positions[n.Name] = i
		}
	}
	return c
}

func (c routeChoices) available(name string) bool {
	_, ok := c.positions[name]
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

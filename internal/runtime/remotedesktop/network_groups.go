package remotedesktop

import (
	"net/netip"
	"strconv"

	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// verifiedNetworkGroup never treats a port, IP family, or transport protocol as
// an independent uplink. Overlay and relay sockets lack physical route evidence.
func verifiedNetworkGroup(lane transportLane) string {
	q, ok := lane.(*quicLane)
	if !ok || q.ps == nil || q.ps.interfaceIndex <= 0 {
		return ""
	}
	return "interface-" + strconv.Itoa(q.ps.interfaceIndex)
}

func publicEgressPrefix(lane transportLane) string {
	q, ok := lane.(*quicLane)
	if !ok || q.ps == nil {
		return ""
	}
	ip := q.ps.publicAddr.Addr()
	if !ip.IsValid() || !ip.Is4() || ip.IsPrivate() || ip.IsLoopback() {
		return ""
	}
	return netip.PrefixFrom(ip, 32).String()
}

// independentLanePool requires both a different pinned NIC and different public
// egress evidence. Unknown routes and same-broadband sockets stay as fallbacks.
func independentLanePool(lanes []transportLane) []transportLane {
	if len(lanes) == 0 {
		return nil
	}
	pool := []transportLane{lanes[0]}
	// IPv6 and IPv4 on one pinned interface share an uplink. Reuse a live
	// sibling's observed IPv4 egress evidence when IPv6 is ranked first.
	egress := make(map[string]string)
	for _, lane := range lanes {
		if lane.Metrics().stateStr() != "healthy" {
			continue
		}
		if g, p := verifiedNetworkGroup(lane), publicEgressPrefix(lane); g != "" && p != "" {
			egress[g] = p
		}
	}
	group := verifiedNetworkGroup(lanes[0])
	prefix := egress[group]
	if group == "" || prefix == "" || lanes[0].Metrics().stateStr() != "healthy" {
		return pool
	}
	groups, prefixes := map[string]bool{group: true}, map[string]bool{prefix: true}
	for _, lane := range lanes[1:] {
		if lane.Metrics().stateStr() != "healthy" {
			continue
		}
		g := verifiedNetworkGroup(lane)
		p := egress[g]
		if g == "" || p == "" || groups[g] || prefixes[p] {
			continue
		}
		groups[g], prefixes[p] = true, true
		pool = append(pool, lane)
	}
	return pool
}

func verifiedEgressCount(lanes []LaneSnapshot) int {
	groups := make(map[string]bool)
	for _, lane := range lanes {
		if lane.NetworkGroup != "" && lane.State == "healthy" {
			groups[lane.NetworkGroup] = true
		}
	}
	return len(groups)
}

func hasBondingLane(lanes []LaneSnapshot) bool {
	for _, lane := range lanes {
		if lane.Role == "bonding" {
			return true
		}
	}
	return false
}

// physicalPunchEndpoints keeps one address per interface and family. Interleave
// families so a second address on one NIC cannot exhaust the socket budget.
func physicalPunchEndpoints(limit int) []nf.PhysicalEndpoint {
	out, err := nf.SelectPhysicalOutbound()
	if err != nil || limit < 1 {
		return nil
	}
	seen := make(map[string]bool)
	var endpoints []nf.PhysicalEndpoint
	max := len(out.AllV6)
	if len(out.AllV4) > max {
		max = len(out.AllV4)
	}
	for i := 0; i < max; i++ {
		for _, list := range [][]nf.PhysicalEndpoint{out.AllV6, out.AllV4} {
			if i >= len(list) {
				continue
			}
			ep := list[i]
			family := "4"
			if ep.IP.Is6() {
				family = "6"
			}
			key := strconv.Itoa(ep.IfIndex) + ":" + family
			if seen[key] {
				continue
			}
			seen[key] = true
			endpoints = append(endpoints, ep)
			if len(endpoints) >= limit {
				return endpoints
			}
		}
	}
	return endpoints
}

package remotedesktop

import (
	"net/netip"
	"strconv"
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
	group := verifiedNetworkGroup(lanes[0])
	prefix := publicEgressPrefix(lanes[0])
	if group == "" || prefix == "" {
		return pool
	}
	groups, prefixes := map[string]bool{group: true}, map[string]bool{prefix: true}
	for _, lane := range lanes[1:] {
		if lane.Metrics().stateStr() != "healthy" {
			continue
		}
		g, p := verifiedNetworkGroup(lane), publicEgressPrefix(lane)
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

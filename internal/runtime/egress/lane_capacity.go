package egress

import "github.com/madou1217/ai_home/internal/runtime/egresssource"

const laneOverflowReason = egresssource.LaneOverflowReason

// fitLaneCapacity gives each binding a first lane before allocating extra
// session slots. The bounded slot count lets us use linear passes instead
// of sorting. Allowed and ScopeNames belong to the immutable plan snapshot.
func fitLaneCapacity(slots int, lanes map[string]*LanePlanSpec, order []string, accounts map[string]*AccountPlanInfo) []LanePlanSpec {
	// Keep denials in the plan for diagnostics and maintenance, never in
	// the capacity budget. A loss of eligibility must free, not take, a slot.
	var denied []LanePlanSpec
	for _, key := range order {
		lane := lanes[key]
		if lane == nil {
			continue
		}
		if len(lane.Allowed) == 0 {
			denied = append(denied, *lane)
			delete(lanes, key)
		}
	}
	if slots > 0 && len(lanes) > slots {
		for slot := SessionLaneLimit - 1; slot > 0 && len(lanes) > slots; slot-- {
			for i := len(order) - 1; i >= 0 && len(lanes) > slots; i-- {
				l := lanes[order[i]]
				if l == nil || l.SessionSlot != slot {
					continue
				}
				delete(lanes, l.Key)
				if len(l.Accounts) > 0 {
					if info := accounts[l.Accounts[0]]; info != nil {
						info.SessionLanesReduced = true
					}
				}
			}
		}
	}
	if slots > 0 && len(lanes) > slots {
		// A singleton conversion would change the promise without saving a
		// slot. Wait until a compatible partner exists before merging either.
		waiting := make(map[string]*LanePlanSpec)
		for i := len(order) - 1; i >= 0 && len(lanes) > slots; i-- {
			key := order[i]
			l := lanes[key]
			if l == nil || l.Strategy != "sticky" || len(l.Accounts) == 0 {
				continue
			}
			info := accounts[l.Accounts[0]]
			if info == nil || info.SharedKey == "" {
				continue
			}
			shared := lanes[info.SharedKey]
			if shared == nil {
				peer := waiting[info.SharedKey]
				if peer == nil {
					waiting[info.SharedKey] = l
					continue
				}
				delete(lanes, peer.Key)
				peerInfo := accounts[peer.Accounts[0]]
				if peerInfo == nil {
					continue
				}
				peerInfo.Key, peerInfo.Downgraded = info.SharedKey, true
				peer.Key, peer.Strategy, peer.AvoidGroup = info.SharedKey, "shared", ""
				shared = peer
				lanes[info.SharedKey] = shared
				order[i] = info.SharedKey
			}
			delete(lanes, key)
			shared.Accounts = append(shared.Accounts, info.AccountRef)
			info.Key, info.Downgraded = info.SharedKey, true
		}
	}
	plan := make([]LanePlanSpec, 0, len(lanes)+len(denied))
	for _, key := range order {
		if lane := lanes[key]; lane != nil {
			plan = append(plan, *lane)
		}
	}
	return append(plan, denied...)
}

// Preserve capacity for an existing account even when another member leaves
// its shared lane. Eligibility for a seat is NOT permission to reuse a port:
// assignLaneSlots still requires the exact owner digest. At startup there
// are no live grants yet, so honor the reservations written before rebind.
func (snap *runtimeSnapshot) prioritizeGrants(owners map[string]int, capacity int) int {
	plan := snap.plan.Plan
	for len(plan) > 0 && len(plan[len(plan)-1].Allowed) == 0 {
		plan = plan[:len(plan)-1]
	}
	if len(plan) <= capacity {
		return len(plan)
	}
	prioritized := make([]LanePlanSpec, 0, len(plan))
	var changed, reserved, waiting []LanePlanSpec
	for _, lane := range plan {
		_, exact := owners[laneOwner(lane)]
		active := false
		for _, ref := range lane.Accounts {
			if snap.state.Lanes[ref] != "" {
				active = true
				break
			}
		}
		switch {
		case active && exact:
			prioritized = append(prioritized, lane)
		case active:
			changed = append(changed, lane)
		case exact:
			reserved = append(reserved, lane)
		default:
			waiting = append(waiting, lane)
		}
	}
	prioritized = append(prioritized, changed...)
	prioritized = append(prioritized, reserved...)
	copy(plan, append(prioritized, waiting...))
	for _, lane := range plan[capacity:] {
		for _, ref := range lane.Accounts {
			info := snap.plan.Accounts[ref]
			info.BlockedReason = laneOverflowReason
		}
	}
	return capacity
}

// Project aggregate capacity independently of the current node page or pool.
func (status *PoolStatusView) describeCapacity(snap *runtimeSnapshot) {
	status.LaneCount = len(snap.lanes)
	if !snap.ready {
		return
	}
	for _, spec := range snap.plan.Plan {
		if spec.SessionSlot > 0 {
			continue
		}
		for _, ref := range spec.Accounts {
			info := snap.plan.Accounts[ref]
			if info == nil {
				continue
			}
			switch {
			case info.BlockedReason == laneOverflowReason:
				status.LaneOverflowAccounts = append(status.LaneOverflowAccounts, ref)
			case info.SessionLanesReduced:
				status.ReducedSessionAccounts = append(status.ReducedSessionAccounts, ref)
			case info.Downgraded:
				status.SharedFallbackAccounts = append(status.SharedFallbackAccounts, ref)
			}
		}
	}
}

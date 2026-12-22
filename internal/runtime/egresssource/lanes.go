package egresssource

const LaneOverflowReason = "egress_pool_lane_overflow"

// The empty grant is authoritative. This optional index only explains why
// it is empty, and must never grant, revoke or redirect a listener on its own.
func ReadLaneOverflow(doc map[string]any, lanes map[string]string) map[string]bool {
	items, _ := doc["laneOverflow"].(map[string]any)
	var overflow map[string]bool
	for ref, value := range items {
		if lane, ok := lanes[ref]; ok && lane == "" && value == true {
			if overflow == nil {
				overflow = make(map[string]bool)
			}
			overflow[ref] = true
		}
	}
	return overflow
}

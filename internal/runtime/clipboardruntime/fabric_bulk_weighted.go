package clipboardruntime

import (
	"math"

	n "github.com/madou1217/ai_home/core/network"
)

// BulkWeightWindow is a bounded allocation horizon, not a concurrency limit.
// A future executor must complete the current assignments before changing
// weights; no already allocated index may be moved to a different lane.
const BulkWeightWindow = 20
const BulkWeightMinPercent = 10
const BulkWeightMaxPercent = 90

// BulkPayloadCost describes confirmed payload only, excluding reused chunks
// and failed operations. OperationMs includes protocol/receipt processing.
type BulkPayloadCost struct {
	Bytes       int
	OperationMs int64
}

// RelativeBulkWeights computes a two-lane share from positive measurements.
// Unknown or non-payload samples must not be supplied as observed bandwidth.
func RelativeBulkWeights(a, b BulkPayloadCost) ([2]int, bool) {
	if a.Bytes <= 0 || b.Bytes <= 0 || a.OperationMs < 0 || b.OperationMs < 0 {
		return [2]int{50, 50}, false
	}
	ra := float64(a.Bytes) / float64(max(a.OperationMs, 1))
	rb := float64(b.Bytes) / float64(max(b.OperationMs, 1))
	weight := max(BulkWeightMinPercent, min(BulkWeightMaxPercent, int(math.Round(100*ra/(ra+rb)))))
	return [2]int{weight, 100 - weight}, true
}

// AllocateBulkWindow assigns each index exactly once within the next bounded
// window, using evenly spaced weighted positions. It is pure: no network,
// goroutines, file I/O, or mutation of previous windows. A zero-weight lane
// gets no assignments. Two nonzero lanes each get at least one when count>=2.
func AllocateBulkWindow(start, count int, weights [2]int) ([2][]int, error) {
	var lanes [2][]int
	if start < 0 || count < 1 || count > BulkWeightWindow || start > math.MaxInt-count || weights[0] < 0 || weights[0] > 100 || weights[1] < 0 || weights[1] > 100 || weights[0]+weights[1] != 100 {
		return lanes, n.ErrPathMode
	}
	quota := (count*weights[0] + 50) / 100
	if count >= 2 && weights[0] > 0 && weights[1] > 0 {
		quota = max(1, min(count-1, quota))
	}
	lanes[0] = make([]int, 0, quota)
	lanes[1] = make([]int, 0, count-quota)
	// The quota, not timing of worker completion, determines ownership.
	// Cumulative rounding spreads the slower lane throughout the window.
	previous := 0
	for offset := 0; offset < count; offset++ {
		target := ((offset+1)*quota + count/2) / count
		lane := 1
		if target > previous {
			lane = 0
		}
		lanes[lane] = append(lanes[lane], start+offset)
		previous = target
	}
	return lanes, nil
}

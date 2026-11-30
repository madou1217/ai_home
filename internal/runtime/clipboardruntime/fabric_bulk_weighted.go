package clipboardruntime

import (
	"context"
	"math"
	"sync"

	n "github.com/madou1217/ai_home/core/network"
)

// BulkWeightWindow is a bounded allocation horizon, not a concurrency limit.
// The executor must complete the current assignments before changing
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

// BulkScheduleWeighted uses two explicitly approved paths, with no replay
// or automatic failover. Each window is completed before the next allocation.
const BulkScheduleWeighted BulkSchedule = "weighted"

type BulkWeightAllocation struct {
	Start    int         `json:"start"`
	Count    int         `json:"count"`
	Weights  [2]int      `json:"weights"`
	Paths    [2]n.PathID `json:"paths"`
	Assigned [2]int      `json:"assigned"`
}

func ValidateWeightedBulkPaths(paths []n.Candidate) error {
	if len(paths) != 2 || paths[0].Mode == paths[1].Mode {
		return n.ErrPathMode
	}
	for _, c := range paths {
		if c.Service != FabricBulkService || (c.Mode != n.TCP && c.Mode != n.QUICEndpoint) {
			return n.ErrPathMode
		}
	}
	return nil
}

// Stats are updated by run under the caller's lock. This executor reads
// them only after all workers of a window have joined. No index is claimed
// twice. A failed operation cancels both lanes and ends this task.
func runWeightedBulk(ctx context.Context, cancel context.CancelFunc, paths []n.Candidate, count int, stats map[n.PathID]BulkPathStats, run func(n.Candidate, int, []byte) (bool, error), waitWindow func(n.Candidate, <-chan struct{}) error) ([]BulkWeightAllocation, error) {
	weights := [2]int{50, 50}
	ids := [2]n.PathID{paths[0].ID, paths[1].ID}
	windows := make([]BulkWeightAllocation, 0, (count+BulkWeightWindow-1)/BulkWeightWindow)
	buffers := [2][]byte{make([]byte, bulkChunk), make([]byte, bulkChunk)}
	for start := 0; start < count; start += BulkWeightWindow {
		if e := ctx.Err(); e != nil {
			return windows, e
		}
		size := min(BulkWeightWindow, count-start)
		lanes, e := AllocateBulkWindow(start, size, weights)
		if e != nil {
			return windows, e
		}
		before := [2]BulkPathStats{stats[ids[0]], stats[ids[1]]}
		var wg sync.WaitGroup
		var once sync.Once
		var first error
		done := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
		for lane := range lanes {
			wg.Add(1)
			go func(lane int) {
				defer wg.Done()
				for _, i := range lanes[lane] {
					if e := ctx.Err(); e != nil {
						once.Do(func() { first = e; cancel() })
						return
					}
					if _, e := run(paths[lane], i, buffers[lane]); e != nil {
						once.Do(func() { first = e; cancel() })
						return
					}
				}
				close(done[lane])
				// Keep exclusive ownership while waiting for the other
				// lane's last receipt. Neither lane starts the next window
				// until both have stopped their idle maintenance.
				if e := waitWindow(paths[lane], done[1-lane]); e != nil {
					once.Do(func() { first = e; cancel() })
				}
			}(lane)
		}
		wg.Wait()
		if first != nil {
			return windows, first
		}
		if e := ctx.Err(); e != nil {
			return windows, e
		}
		windows = append(windows, BulkWeightAllocation{Start: start, Count: size, Weights: weights, Paths: ids, Assigned: [2]int{len(lanes[0]), len(lanes[1])}})
		var costs [2]BulkPayloadCost
		valid := true
		for i, id := range ids {
			after := stats[id]
			delta := after.PayloadBytes - before[i].PayloadBytes
			if after.ReusedChunks != before[i].ReusedChunks || delta <= 0 {
				valid = false
			}
			costs[i] = BulkPayloadCost{Bytes: delta, OperationMs: after.OperationMs - before[i].OperationMs}
		}
		if valid {
			if next, ok := RelativeBulkWeights(costs[0], costs[1]); ok {
				weights = next
			}
		}
	}
	return windows, nil
}

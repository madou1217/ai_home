package appsessions

import (
	"context"
	"time"
)

func needsProcessList(document *storeDocument) bool {
	for _, row := range document.Instances {
		if !row.Manual && row.Status != StatusExited && row.ProfileDir != "" {
			return true
		}
	}
	return false
}

// Normal polls need only per-PID kernel reads. Discovery (ps, WMIC or
// PowerShell) runs in maintenance or at launch, never on an HTTP read.
func (store *Store) refresh(ctx context.Context, document *storeDocument, now time.Time, discover bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	claimed := make(map[int]struct{})
	changed := refreshTracked(document.Instances, now, claimed)
	var unresolved []*Instance
	for i := range document.Instances {
		row := &document.Instances[i]
		if row.Manual || row.Status == StatusExited || len(row.PIDStarts) > 0 {
			continue
		}
		row.pending = discover || row.Status != StatusStarting
		unresolved = append(unresolved, row)
	}
	if len(unresolved) == 0 || !discover {
		return changed, nil
	}
	processes, err := listProcesses(ctx)
	if err != nil || len(processes) == 0 {
		return changed, ctx.Err()
	}
	// Exact profiles take precedence over launching the same executable directly.
	for _, profiled := range []bool{true, false} {
		for _, row := range unresolved {
			if (row.ProfileDir != "") != profiled {
				continue
			}
			candidates := discoveryCandidates(*row, processes)
			pids, adopted, _ := matchPIDs(*row, candidates, now, claimed)
			if row.Adopted && len(pids) == 0 {
				for _, p := range candidates {
					if _, used := claimed[p.PID]; !used && matchesExecutable(*row, p.Command) && !isHelperProcess(p.Command) {
						pids = append(pids, p.PID)
						adopted = true
					}
				}
			}
			for _, pid := range pids {
				claimed[pid] = struct{}{}
			}
			if len(pids) > 0 {
				pins := pinProcesses(pids)
				if len(pins) != len(pids) {
					continue
				}
				row.PIDs, row.PIDStarts, row.Adopted = pids, pins, adopted
				row.Live, row.Status, row.ExitedAtMs = true, StatusRunning, 0
				row.pending = false
				changed = true
				continue
			}
			if row.Status == StatusStarting && now.Sub(time.UnixMilli(row.StartedAtMs)) < 2*time.Minute {
				row.pending = false
				continue
			}
			// A partial process listing is not evidence against a pinned process.
			if len(row.PIDs) > 0 && !allGone(*row) {
				continue
			}
			row.Live, row.Status, row.ExitedAtMs = false, StatusExited, now.UnixMilli()
			row.pending, row.ExitObserved, row.PIDStarts = false, true, nil
			changed = true
		}
	}
	return changed, nil
}

func allGone(row Instance) bool {
	for _, pid := range row.PIDs {
		proc, err := inspectProcess(pid)
		if err != nil || (!proc.start.IsZero() && (row.PIDStarts[pid] == 0 || row.PIDStarts[pid] == proc.start.UnixMicro())) {
			return false
		}
	}
	return true
}

package appsessions

import (
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A PID by itself is not an identity. Keep the kernel creation time in the
// ledger, not an estimate derived from the age printed by ps.
type processIdentity struct {
	start    time.Time
	name     string
	terminal *bool
}

func processStamp(pid int) int64 {
	if pid > 1 {
		if p, err := inspectProcess(pid); err == nil && !p.start.IsZero() {
			return p.start.UnixMicro()
		}
	}
	return 0
}

func sameGeneration(pid int, stamp int64) bool {
	return stamp != 0 && processStamp(pid) == stamp
}

func pinProcesses(pids []int) map[int]int64 {
	pins := make(map[int]int64, len(pids))
	for _, pid := range pids {
		if start := processStamp(pid); start != 0 {
			pins[pid] = start
		}
	}
	return pins
}

// Older records have no generation. Require both the expected launcher image
// and a start no later than registration (the ledger truncates to ms).
func legacyLauncher(row *Instance, pid int, name string) bool {
	base := func(s string) string { return strings.TrimSuffix(strings.ToLower(filepath.Base(s)), ".exe") }
	if row.ProfileDir == "provider-cli:"+row.AppID+":"+strconv.Itoa(pid) {
		switch base(name) {
		case "aih-go", "aih", "ai-home":
			return true
		}
		return false
	}
	return row.Executable != "" && name != "" && base(row.Executable) == base(name)
}

// Launchers supply exact PIDs, not a browser profile. Reconcile the newest
// registration first. Inaccessible processes must not be counted, signalled,
// or mistaken for evidence that an app has exited.
func refreshTracked(instances []Instance, now time.Time, claimed map[int]struct{}) bool {
	changed := false
	for i := len(instances) - 1; i >= 0; i-- {
		row := &instances[i]
		if (!row.Manual && len(row.PIDStarts) == 0) || !row.ActiveNow() {
			continue
		}
		row.pending = false
		row.CLITerminal = nil
		var pids []int
		starts := make(map[int]int64, len(row.PIDs))
		for _, pid := range row.PIDs {
			if _, used := claimed[pid]; used || pid <= 1 {
				continue
			}
			p, err := inspectProcess(pid)
			if err != nil {
				row.pending = true
				claimed[pid] = struct{}{}
				continue
			}
			if p.start.IsZero() {
				continue
			}
			if pinned := row.PIDStarts[pid]; pinned != 0 {
				if pinned != p.start.UnixMicro() {
					continue
				}
			} else if !row.Manual || p.start.UnixMilli() > row.StartedAtMs {
				continue
			} else if !legacyLauncher(row, pid, p.name) {
				row.pending = true
				continue
			}
			pids = append(pids, pid)
			starts[pid] = p.start.UnixMicro()
			claimed[pid] = struct{}{}
			// Reuse this generation check; no argv scan or ledger write just
			// for a presentation hint. A group has no single controlling TTY.
			if row.Manual && row.Kind == "cli" && len(row.PIDs) == 1 {
				row.CLITerminal = p.terminal
			}
		}
		if row.pending {
			continue
		}
		if len(pids) == 0 {
			row.Live, row.Status, row.ExitedAtMs = false, StatusExited, now.UnixMilli()
			row.ExitObserved, row.PIDStarts = true, nil
			// Preserve the last PIDs for audit, never for signalling.
			changed = true
		} else if !samePIDs(row.PIDs, pids) || !maps.Equal(row.PIDStarts, starts) || !row.Live || row.Status != StatusRunning {
			row.PIDs, row.PIDStarts = pids, starts
			row.Live, row.Status, row.ExitedAtMs = true, StatusRunning, 0
			changed = true
		}
	}
	return changed
}

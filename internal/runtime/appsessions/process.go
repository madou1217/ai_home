package appsessions

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Process is one OS process visible to the launcher.
type Process struct {
	PID       int
	ParentPID int
	Command   string
	StartedAt time.Time
}

// matchPIDs selects the main process(es) for an instance.
//
// Ownership rules:
//   - a Chromium profile (--user-data-dir) is the strongest identity and is
//     matched exactly;
//   - a process belongs to at most one instance (the caller passes `claimed`);
//   - a launch without a profile claims the unclaimed process whose start time
//     is closest to the recorded launch time, not every process in a wide
//     window. The old "now + 10s" window let a direct Chrome row absorb every
//     proxied Chrome started afterwards, so "kill all" double-counted kills.
//
// If no process matches, a single-instance app may have handed off to an
// existing process; adoption is still restricted to a starting, non-exited row.
func matchPIDs(instance Instance, processes []Process, now time.Time, claimed map[int]struct{}) ([]int, bool, int64) {
	if instance.ExitedAtMs > 0 || (instance.Status == StatusStarting && now.Sub(time.UnixMilli(instance.StartedAtMs)) > 2*time.Minute) {
		return nil, false, 0
	}
	started := time.UnixMilli(instance.StartedAtMs)
	if instance.ProfileDir != "" {
		var matched []int
		for _, process := range processes {
			if process.PID <= 0 || process.Command == "" || isHelperProcess(process.Command) {
				continue
			}
			if _, used := claimed[process.PID]; used {
				continue
			}
			if matchesExecutable(instance, process.Command) && matchesProfile(process.Command, instance.ProfileDir) {
				matched = append(matched, process.PID)
			}
		}
		return matched, false, 0
	}

	var best Process
	bestDelta := time.Duration(1<<63 - 1)
	found := false
	for _, process := range processes {
		if process.PID <= 0 || process.Command == "" || isHelperProcess(process.Command) {
			continue
		}
		if _, used := claimed[process.PID]; used {
			continue
		}
		if !matchesExecutable(instance, process.Command) {
			continue
		}
		if !instance.Proxied && strings.Contains(process.Command, "app-proxy") {
			continue
		}
		delta := process.StartedAt.Sub(started)
		if delta < 0 {
			delta = -delta
		}
		if delta > 15*time.Second {
			continue
		}
		if !found || delta < bestDelta || (delta == bestDelta && process.StartedAt.After(best.StartedAt)) {
			best = process
			bestDelta = delta
			found = true
		}
	}
	if found {
		return []int{best.PID}, false, 0
	}
	if instance.Status != StatusStarting || instance.ExitedAtMs > 0 || now.Sub(started) > 2*time.Minute {
		return nil, false, 0
	}
	var adoptedStart time.Time
	for _, process := range processes {
		if process.PID <= 0 || process.Command == "" || isHelperProcess(process.Command) {
			continue
		}
		if _, used := claimed[process.PID]; used {
			continue
		}
		if !matchesInstance(instance, process.Command) {
			continue
		}
		if !instance.Proxied && strings.Contains(process.Command, "app-proxy") {
			continue
		}
		if adoptedStart.IsZero() || process.StartedAt.After(adoptedStart) {
			adoptedStart = process.StartedAt
			best = process
		}
	}
	if !adoptedStart.IsZero() {
		return []int{best.PID}, true, adoptedStart.UnixMilli()
	}
	return nil, false, 0
}

// Only expand to helpers on the exact profile. Never widen a manual provider
// key or a stale ID to another process with the same executable.
func killTargets(instance Instance, processes []Process) map[int]int64 {
	if !instance.Live || !instance.ActiveNow() || instance.pending {
		return nil
	}
	targets := make(map[int]int64)
	for pid, stamp := range instance.PIDStarts {
		if sameGeneration(pid, stamp) {
			targets[pid] = stamp
		}
	}
	if len(targets) == 0 || instance.Manual || instance.ProfileDir == "" {
		return targets
	}
	for _, proc := range processes {
		if _, child := instance.PIDStarts[proc.ParentPID]; !child || !sameGeneration(proc.ParentPID, instance.PIDStarts[proc.ParentPID]) {
			continue
		}
		if _, main := targets[proc.PID]; !main && isHelperProcess(proc.Command) && matchesProfile(proc.Command, instance.ProfileDir) {
			if stamp := processStamp(proc.PID); stamp != 0 {
				targets[proc.PID] = stamp
			}
		}
	}
	return targets
}

func matchesProfile(command, profile string) bool {
	before, tail, found := strings.Cut(command, "--user-data-dir="+profile)
	return found && (before == "" || strings.ContainsAny(before[len(before)-1:], " \t\"'")) && (tail == "" || strings.ContainsAny(tail[:1], " \t\"'"))
}

// Recheck the original generation both before TERM and after the grace period.
func terminateProcesses(ctx context.Context, targets map[int]int64) ([]int, error) {
	var signalled []int
	var errs []error
	for pid, stamp := range targets {
		if !sameGeneration(pid, stamp) {
			continue
		}
		if err := signalProcess(ctx, pid, false); err != nil {
			errs = append(errs, err)
		} else {
			signalled = append(signalled, pid)
		}
	}
	if len(signalled) == 0 {
		return nil, errors.Join(errs...)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		alive := false
		force := time.Now().After(deadline)
		for _, pid := range signalled {
			if !sameGeneration(pid, targets[pid]) {
				continue
			}
			alive = true
			if force {
				if err := signalProcess(ctx, pid, true); err != nil {
					errs = append(errs, err)
				}
			}
		}
		if !alive || force {
			return signalled, errors.Join(errs...)
		}
		select {
		case <-ctx.Done():
			return signalled, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func matchesInstance(instance Instance, command string) bool {
	// A proxied Chromium launch owns exactly one isolated profile. Falling back
	// to executable matching would absorb a concurrently running direct Chrome
	// (and every other browser window) into the proxied instance's PID list.
	if instance.ProfileDir != "" {
		return matchesProfile(command, instance.ProfileDir)
	}
	return matchesExecutable(instance, command)
}

func isHelperProcess(command string) bool {
	lower := strings.ToLower(command)
	for _, marker := range []string{
		"--type=", "helper", "crashpad", "gpu-process", "renderer",
		"utility-sub-type", "webview", "--extension-process",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// PIDsForExecutable returns live processes whose command line contains the
// executable name, excluding helper processes and the given PIDs. UWP apps
// spawn siblings that are not descendants of the activation root, so a strict
// guard must attach them explicitly.
func PIDsForExecutable(executable string, exclude []int) []int {
	executable = strings.TrimSpace(executable)
	if executable == "" {
		return nil
	}
	skip := make(map[int]struct{}, len(exclude))
	for _, pid := range exclude {
		skip[pid] = struct{}{}
	}
	processes, err := listProcesses(context.Background())
	if err != nil {
		return nil
	}
	var out []int
	for _, process := range processes {
		if process.PID <= 0 || process.Command == "" || isHelperProcess(process.Command) {
			continue
		}
		if _, used := skip[process.PID]; used {
			continue
		}
		if matchesExecutable(Instance{Executable: executable}, process.Command) {
			out = append(out, process.PID)
		}
	}
	return out
}

// A path in arguments (e.g. an editor or a shell inspecting that app) is not
// evidence of ownership. Match only the image at the beginning of argv.
func matchesExecutable(instance Instance, command string) bool {
	command = strings.TrimSpace(command)
	quoted := strings.HasPrefix(command, `"`)
	command = strings.TrimPrefix(command, `"`)
	path := strings.TrimSpace(instance.Path)
	if runtime.GOOS == "darwin" && strings.HasSuffix(strings.ToLower(path), ".app") {
		return strings.HasPrefix(command, filepath.Join(path, "Contents", "MacOS")+string(filepath.Separator))
	}
	for _, candidate := range []string{instance.Executable, path} {
		if candidate == "" {
			continue
		}
		if runtime.GOOS == "windows" {
			command = strings.ToLower(command)
			candidate = strings.ToLower(candidate)
		}
		image := command
		if filepath.Base(candidate) == candidate {
			if runtime.GOOS == "windows" && !strings.HasSuffix(candidate, ".exe") {
				candidate += ".exe"
			}
			if quoted {
				image, _, _ = strings.Cut(command, `"`)
			} else if fields := strings.Fields(command); len(fields) > 0 {
				image = fields[0]
			}
			if filepath.Base(image) == candidate {
				return true
			}
			continue
		}
		if tail, ok := strings.CutPrefix(image, candidate); ok && (tail == "" || strings.ContainsAny(tail[:1], " \t\"")) {
			return true
		}
	}
	return false
}

// An unpinned pre-upgrade row must not be allowed to claim a fresh launch
// through a reused profile or executable. Narrow it to the recorded PIDs.
func discoveryCandidates(row Instance, processes []Process) []Process {
	if row.Status == StatusStarting && len(row.PIDs) == 0 {
		return processes
	}
	var candidates []Process
	for _, proc := range processes {
		if !slices.Contains(row.PIDs, proc.PID) {
			continue
		}
		p, err := inspectProcess(proc.PID)
		if err != nil || p.start.IsZero() || p.start.UnixMilli() > row.StartedAtMs {
			continue
		}
		candidates = append(candidates, proc)
	}
	return candidates
}

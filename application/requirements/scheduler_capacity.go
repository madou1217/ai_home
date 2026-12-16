package requirements

import "time"

const (
	dynamicFloor    = 4
	parallelCeiling = 10
	rampInterval    = 10 * time.Second
	cooldown        = 30 * time.Second
)

// One immutable budget per settings revision. A restart, an expired observation
// or a configuration change cannot inherit a previous account's high limit.
type parallelBudget struct {
	version             int64
	limit               int
	observed, growAfter time.Time
}

func (b *parallelBudget) fresh(version int64, now time.Time) bool {
	return b != nil && b.version == version && !now.Before(b.observed) && now.Sub(b.observed) < cooldown
}

// EffectiveParallel is shared by status, scans and the final locked claim.
// Neither status polling nor saving the board can ramp the scheduler.
func (s *Service) EffectiveParallel(settings SchedulerSettings) int {
	settings = settings.Normalized()
	if !settings.DynamicParallel {
		return settings.MaxParallel
	}
	if b := s.budget.Load(); settings.Enabled && b.fresh(settings.UpdatedAt, s.clock()) {
		return min(b.limit, settings.MaxParallel)
	}
	return dynamicFloor
}

// BackoffScheduler serializes an immediate decrease with every claim. An old
// scan must not overwrite the budget of a more recent settings revision.
func (s *Service) BackoffScheduler(version int64) {
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	if b := s.budget.Load(); b != nil && b.version == version {
		s.backoffLocked()
	}
}

func (s *Service) backoffLocked() {
	if b := s.budget.Load(); b != nil {
		now := s.clock()
		s.budget.Store(&parallelBudget{version: b.version, limit: dynamicFloor, observed: now, growAfter: now.Add(cooldown)})
		if b.limit != dynamicFloor {
			s.Notify()
		}
	}
}

// ObserveSchedulerLoad runs once at the end of a serialized scheduling tick.
// Estimate from the pre-dispatch board, not the (possibly much larger) ready
// counter. A higher budget applies to future claims only, never preempts work,
// and does not change the CAS version or the persisted execution profile.
func (s *Service) ObserveSchedulerLoad(snapshot Snapshot, unhealthy bool) {
	settings := snapshot.Settings
	if !settings.Enabled || !settings.DynamicParallel {
		return
	}
	active, waiting := schedulerDemand(snapshot)
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	prev := s.budget.Load()
	if prev != nil && prev.version > settings.UpdatedAt {
		return
	}
	now := s.clock()
	next := &parallelBudget{version: settings.UpdatedAt, limit: dynamicFloor, observed: now, growAfter: now.Add(rampInterval)}
	if prev.fresh(next.version, now) {
		next.limit, next.growAfter = prev.limit, prev.growAfter
	}
	switch {
	case unhealthy:
		next.limit, next.growAfter = dynamicFloor, now.Add(cooldown)
	case active+waiting < next.limit:
		next.limit = max(dynamicFloor, active+waiting)
	case active >= next.limit && waiting > 0 && next.limit < settings.MaxParallel && !now.Before(next.growAfter):
		next.limit++
		next.growAfter = now.Add(rampInterval)
	}
	s.budget.Store(next)
	if prev != nil && prev.limit != next.limit {
		s.Notify()
	}
}

// This is only a demand signal. The actual claim still checks current accounts,
// workspace reservations, dependencies and source receipts under submitMu.
func schedulerDemand(snapshot Snapshot) (active, waiting int) {
	byID := make(map[string]*Requirement, len(snapshot.Requirements))
	for i := range snapshot.Requirements {
		item := &snapshot.Requirements[i]
		byID[item.ID] = item
		if item.OccupiesExecutionSlot() {
			active++
		}
	}
	workspaces := make(map[string]bool)
	for i := range snapshot.Requirements {
		item := &snapshot.Requirements[i]
		if item.WorkspacePath == "" || item.WorkspaceBlockedBy != "" || item.StageAccountIssue != "" || item.OccupiesExecutionSlot() {
			continue
		}
		if item.Status == StatusReady {
			if item.Workflow == nil && (snapshot.Settings.Provider == "" || snapshot.Settings.Model == "") {
				continue
			}
		} else if !item.NeedsStageReconciliation(true) || !item.WaitingForStageSlot() {
			continue
		}
		if parallel, seen := workspaces[item.WorkspacePath]; seen && (!parallel || !item.Parallel) {
			continue
		}
		ready := true
		for _, id := range item.DependsOn {
			dep := byID[id]
			if dep == nil || !dep.reviewedDependency() || item.RequirePublishedDeps && !hasSourceReceipt(*dep) {
				ready = false
				break
			}
		}
		if ready {
			workspaces[item.WorkspacePath] = item.Parallel
			waiting++
		}
	}
	return
}

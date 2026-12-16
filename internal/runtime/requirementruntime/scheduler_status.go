package requirementruntime

import (
	"context"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
)

// Status preserves the legacy Go port. Unavailable counts are not evidence
// that there are free slots, nor an error from the last actual scheduling run.
func (scheduler *Scheduler) Status() requirements.SchedulerStatus {
	_, status, err := scheduler.ReadStatus(context.Background())
	if err != nil {
		return requirements.SchedulerStatus{Unavailable: true, LastError: "调度状态暂不可用，请刷新看板核对"}
	}
	return status
}

// ReadStatus uses the caller's cancellation and one bounded, fresh read for
// both halves of the standalone response. Never merge a previous configuration.
func (scheduler *Scheduler) ReadStatus(ctx context.Context) (requirements.SchedulerSettings, requirements.SchedulerStatus, error) {
	if scheduler == nil || scheduler.service == nil {
		return requirements.SchedulerSettings{}, requirements.SchedulerStatus{}, requirements.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	snapshot, err := scheduler.service.SchedulerSnapshot(ctx)
	if err != nil {
		return requirements.SchedulerSettings{}, requirements.SchedulerStatus{}, err
	}
	status := scheduler.StatusFromSnapshot(snapshot)
	if ctx.Err() != nil {
		return requirements.SchedulerSettings{}, requirements.SchedulerStatus{}, requirements.ErrUnavailable
	}
	return snapshot.Settings, status, nil
}

// StatusFromSnapshot reads only the scheduler's last run under the lock. Never
// reload the board or recheck stage accounts while rendering an existing snapshot.
func (scheduler *Scheduler) StatusFromSnapshot(snapshot requirements.Snapshot) requirements.SchedulerStatus {
	if scheduler == nil || scheduler.service == nil {
		return requirements.SchedulerStatus{Unavailable: true}
	}
	settings := snapshot.Settings
	status := requirements.SchedulerStatus{
		Enabled:           settings.Enabled,
		ServerProfileID:   settings.ServerProfileID,
		ServerLabel:       settings.ServerLabel,
		Provider:          settings.Provider,
		Model:             settings.Model,
		AccountRef:        settings.AccountRef,
		ReasoningEffort:   settings.ReasoningEffort,
		ServiceTier:       settings.ServiceTier,
		DynamicParallel:   settings.DynamicParallel,
		EffectiveParallel: scheduler.service.EffectiveParallel(settings),
		MaxParallel:       settings.MaxParallel,
	}
	for i := range snapshot.Requirements {
		item := &snapshot.Requirements[i]
		// A hold still reserves capacity in RunOnce and checkExecutionCapacity,
		// but it is not a running model or a request for user input.
		if item.OutcomePending() {
			status.Unconfirmed++
			continue
		}
		switch item.Status {
		case requirements.StatusRunning, requirements.StatusWaiting:
			status.Running++
		case requirements.StatusQueued:
			status.Queued++
		case requirements.StatusReady:
			status.Ready++
		}
	}
	scheduler.mu.Lock()
	status.LastRun = scheduler.lastRun
	status.LastError = scheduler.lastError
	scheduler.mu.Unlock()
	return status
}

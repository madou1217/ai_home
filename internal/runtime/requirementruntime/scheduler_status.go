package requirementruntime

import (
	"context"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
)

// Status is for standalone scheduler reads, where no board has been loaded.
func (scheduler *Scheduler) Status() requirements.SchedulerStatus {
	if scheduler == nil || scheduler.service == nil {
		return requirements.SchedulerStatus{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Standalone reads still report settings if listing cards fails or times out.
	settings, err := scheduler.service.Settings(ctx)
	snapshot, _ := scheduler.service.List(ctx)
	snapshot.Settings = settings
	status := scheduler.StatusFromSnapshot(snapshot)
	if err != nil && status.LastError == "" {
		status.LastError = err.Error()
	}
	return status
}

// StatusFromSnapshot reads only the scheduler's last run under the lock. Never
// reload the board or recheck stage accounts while rendering an existing snapshot.
func (scheduler *Scheduler) StatusFromSnapshot(snapshot requirements.Snapshot) requirements.SchedulerStatus {
	if scheduler == nil || scheduler.service == nil {
		return requirements.SchedulerStatus{}
	}
	settings := snapshot.Settings
	status := requirements.SchedulerStatus{
		Enabled:         settings.Enabled,
		ServerProfileID: settings.ServerProfileID,
		ServerLabel:     settings.ServerLabel,
		Provider:        settings.Provider,
		Model:           settings.Model,
		AccountRef:      settings.AccountRef,
		ReasoningEffort: settings.ReasoningEffort,
		ServiceTier:     settings.ServiceTier,
		MaxParallel:     settings.MaxParallel,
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

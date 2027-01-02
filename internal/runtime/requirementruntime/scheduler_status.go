package requirementruntime

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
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
		OrchestrationMode: string(requirements.OrchestrationModeSingle),
	}
	if orch := settings.Orchestration; orch != nil {
		normalized := orch.Normalized()
		status.OrchestrationMode = string(normalized.Mode)
		switch normalized.Mode {
		case requirements.OrchestrationModeCustom:
			drive, profile := normalized.ActiveProfile()
			status.OrchestrationDriveMode = drive
			status.OrchestrationEnabledRoles = profile.EnabledRoles()
			status.OrchestrationRoleModels = profile.RoleModelSummary()
		case requirements.OrchestrationModeInheritCodex:
			status.OrchestrationDriveMode = normalized.DriveMode
			if strings.TrimSpace(scheduler.AIHomeDir) != "" {
				if store, err := codexagents.NewStore(scheduler.AIHomeDir); err == nil {
					readCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
					cfg, readErr := store.Global(readCtx)
					cancel()
					if readErr == nil {
						mode := codexagents.DriveModeAIHServer
						if normalized.DriveMode == string(codexagents.DriveModeOAuth) {
							mode = codexagents.DriveModeOAuth
						} else if normalized.DriveMode == "" {
							mode = cfg.DefaultDriveMode
						}
						status.OrchestrationDriveMode = string(mode)
						if raw, err := json.Marshal(cfg.Profiles.ProfileFor(mode)); err == nil {
							var profile requirements.OrchestrationProfile
							if json.Unmarshal(raw, &profile) == nil {
								status.OrchestrationEnabledRoles = profile.EnabledRoles()
								status.OrchestrationRoleModels = profile.RoleModelSummary()
							}
						}
					}
				}
			}
		}
	}
	for i := range snapshot.Requirements {
		item := &snapshot.Requirements[i]
		if item.Status == requirements.StatusReady && item.WorkspaceBlockedBy != "" {
			status.WorkspaceBlocked++
		}
		if item.ReviewVerdict == "changes_requested" || item.Status == requirements.StatusBlocked || item.OutcomePending() {
			status.PendingRework++
		}
		if item.Status == requirements.StatusReview && isPendingAcceptance(*item) {
			status.PendingAcceptance++
		}
		if item.Status == requirements.StatusDone && item.CommitSHA != "" && item.ReviewSnapshot != nil && item.ReviewedAt > 0 && item.Publication == nil {
			status.PendingPublication++
		}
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

func isPendingAcceptance(item requirements.Requirement) bool {
	if item.Workflow != nil {
		return item.ReviewVerdict == "approve"
	}
	if strings.TrimSpace(item.SessionID) == "" || strings.TrimSpace(item.TurnID) == "" || len(item.Steps) == 0 {
		return false
	}
	for _, step := range item.Steps {
		if step.Status != "done" || strings.TrimSpace(step.OutputSummary) == "" || step.CompletedAt == 0 {
			return false
		}
	}
	return true
}

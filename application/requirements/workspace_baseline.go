package requirements

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type workspaceStartCheck struct {
	item          Requirement
	path          string
	checkBaseline bool
	baselineID    string
	baselineSHA   string
}

func latestReviewedWorkspaceVersion(all []Requirement, path string) *Requirement {
	var latest *Requirement
	for i := range all {
		other := &all[i]
		// The path resolves the execution surface; legacy empty kind and "local"
		// are not different repositories.
		if other.WorkspacePath != path || (other.Status != StatusDone && other.Status != StatusArchived) ||
			other.CommitSHA == "" || other.ReviewedCommitSHA != other.CommitSHA ||
			other.ReviewedAt == 0 || other.ReviewedRevision != other.ExecutionRevision {
			continue
		}
		if latest == nil || other.SubmittedAt > latest.SubmittedAt ||
			(other.SubmittedAt == latest.SubmittedAt && other.ID > latest.ID) {
			latest = other
		}
	}
	return latest
}

// Called under submitMu after the filesystem check and before claiming capacity.
func (service *Service) checkWorkspaceBaselineStillCurrent(ctx context.Context, checked workspaceStartCheck) error {
	if !checked.checkBaseline {
		return nil
	}
	all, err := service.store.ListRequirements(ctx)
	if err != nil {
		return err
	}
	latest := latestReviewedWorkspaceVersion(all, checked.path)
	id, sha := "", ""
	if latest != nil {
		id, sha = latest.ID, latest.CommitSHA
	}
	if id != checked.baselineID || sha != checked.baselineSHA {
		return fmt.Errorf("%w: 工作区的验收版本已变化，请重新核对后启动", ErrConflict)
	}
	return nil
}

// Root/follow-up requirements without dependencies may explicitly review
// existing workspace changes. Dependent tasks never silently adopt them.
func (service *Service) verifyWorkspaceBeforeStart(ctx context.Context, id, path, kind string, resume bool) (workspaceStartCheck, error) {
	service.submitMu.Lock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, err
	}
	original := item
	if item.Status != StatusReady && !(resume && item.Status == StatusPaused && item.SessionID == "") {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, fmt.Errorf("%w: 需求当前不可启动", ErrConflict)
	}
	if path != "" {
		item.WorkspacePath = path
	}
	if strings.TrimSpace(kind) != "" {
		item.WorkspaceKind = strings.TrimSpace(kind)
	}
	checked := workspaceStartCheck{item: original, path: item.WorkspacePath, checkBaseline: len(item.DependsOn) > 0}
	settings, err := service.store.GetSchedulerSettings(ctx)
	if err == nil {
		err = service.ensureExecutionCapacity(ctx, item, settings)
	}
	if err != nil {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, err
	}
	if !checked.checkBaseline {
		service.submitMu.Unlock()
		return checked, nil
	}
	all, err := service.store.ListRequirements(ctx)
	service.submitMu.Unlock()
	if err != nil {
		return workspaceStartCheck{}, err
	}
	latest := latestReviewedWorkspaceVersion(all, item.WorkspacePath)
	if latest == nil {
		return checked, nil
	}
	checked.baselineID, checked.baselineSHA = latest.ID, latest.CommitSHA
	verifier, available := service.submitter.(WorkspaceVerifier)
	if !available {
		return workspaceStartCheck{}, fmt.Errorf("%w: 工作区版本核对能力未就绪", ErrUnavailable)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err = verifier.VerifyWorkspace(checkCtx, item, latest.CommitSHA)
	cancel()
	if err == nil {
		return checked, nil
	}
	if !errors.Is(err, ErrConflict) {
		return workspaceStartCheck{}, err
	}
	// Surface durable drift instead of silently skipping a ready card forever.
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, loadErr := service.store.GetRequirement(context.WithoutCancel(ctx), id)
	if loadErr != nil {
		return workspaceStartCheck{}, loadErr
	}
	if current.UpdatedAt != original.UpdatedAt || current.Status != original.Status || current.SessionID != "" {
		return workspaceStartCheck{}, fmt.Errorf("%w: 核对工作区时需求已变化", ErrConflict)
	}
	current.Status, current.LastError = StatusBlocked, err.Error()
	current.CurrentAction = "工作区与最近验收版本不一致"
	current.NextAction = "检查差异；创建无前置依赖的补充需求验收差异，或明确恢复后重新排期"
	current.ProgressNote, current.UpdatedAt = current.CurrentAction, service.Now()
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: "workspace.drift",
		Message: current.LastError, At: current.UpdatedAt, StepIndex: -1,
		Revision: current.ExecutionRevision, Actor: "scheduler", Progress: current.Progress}
	if saveErr := service.store.SaveRequirementWithEvent(context.WithoutCancel(ctx), current, event); saveErr != nil {
		return workspaceStartCheck{}, saveErr
	}
	service.Notify()
	return workspaceStartCheck{}, err
}

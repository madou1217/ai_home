package requirements

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"
)

const workspaceDriftAction = "工作区与最近验收版本不一致"

type workspaceStartCheck struct {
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
	if latest == nil {
		// A linked checkout inherits the pinned delivery, not future changes
		// to the original workspace. Never manufacture a reviewed version.
		for i := range all {
			if all[i].WorkspacePath == path {
				if move := all[i].StageWorktree(); move != nil {
					return move.publishedBase(all)
				}
			}
		}
	}
	return latest
}

// A stopped Do leaves a frozen exit checkpoint. Only exact matches against
// an unaccepted sibling on this baseline can explain otherwise real drift.
func pendingSiblingBoundaries(all []Requirement, item Requirement, baseline string) map[string]string {
	var boundaries map[string]string
	for _, other := range all {
		if other.ID == item.ID || other.WorkspacePath != item.WorkspacePath || other.Workflow == nil ||
			(other.Status != StatusBlocked && other.Status != StatusReady) || (other.Parallel && item.Parallel) {
			continue
		}
		active := other.activeRun()
		if active == nil || (active.Status == "cancelled" && other.Status == StatusBlocked) {
			continue
		}
		for i := len(other.StageRuns) - 1; i >= 0; i-- {
			run := other.StageRuns[i]
			if run.Stage != "do" {
				continue
			}
			if run.BoundarySHA != "" && run.BoundaryParent == baseline &&
				run.TurnID != "" && run.BoundaryTurnID == run.TurnID {
				if boundaries == nil {
					boundaries = make(map[string]string)
				}
				boundaries[other.ID] = run.BoundarySHA
			}
			break
		}
	}
	return boundaries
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
	return checked.verifyCurrentBaseline(all)
}

func (checked workspaceStartCheck) verifyCurrentBaseline(all []Requirement) error {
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

// Manual execution of a plain card pins the defaults seen on that device.
// Recheck under submitMu both before inspecting Git and before any write.
func (service *Service) startSettings(ctx context.Context, expected int64) (SchedulerSettings, error) {
	settings, err := service.store.GetSchedulerSettings(ctx)
	if err == nil && expected != 0 && settings.UpdatedAt != expected {
		return SchedulerSettings{}, fmt.Errorf("%w: 调度配置已变化，请刷新并核对执行账号", ErrConflict)
	}
	return settings, err
}

// Root/follow-up requirements without dependencies may explicitly review
// existing workspace changes. Dependent tasks never silently adopt them.
func (service *Service) verifyWorkspaceBeforeStart(ctx context.Context, expected Requirement, resume bool, settingsVersion int64) (workspaceStartCheck, error) {
	id := expected.ID
	service.submitMu.Lock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, err
	}
	if !sameDispatchSnapshot(item, expected) {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, dispatchConflict(item, expected, "启动前需求已变化，请重试")
	}
	if item.Status != StatusReady && !(resume && item.Status == StatusPaused && item.SessionID == "") {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, fmt.Errorf("%w: 需求当前不可启动", ErrConflict)
	}
	path, err := NormalizeWorkspacePath(item.WorkspacePath)
	if err != nil || path == "" || path != item.WorkspacePath {
		service.submitMu.Unlock()
		return workspaceStartCheck{}, fmt.Errorf("%w: 请先保存有效的工作区路径", ErrInvalid)
	}
	checked := workspaceStartCheck{path: path, checkBaseline: len(item.DependsOn) > 0}
	settings, err := service.startSettings(ctx, settingsVersion)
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
	boundaries := pendingSiblingBoundaries(all, item, latest.CommitSHA)
	for sibling, boundary := range boundaries {
		verifyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		boundaryErr := verifier.VerifyWorkspace(verifyCtx, item, boundary)
		cancel()
		if boundaryErr == nil {
			return workspaceStartCheck{}, fmt.Errorf("%w: 工作区与需求 %s 的待验收执行快照一致，等待该需求处理", ErrConflict, sibling)
		}
		if !errors.Is(boundaryErr, ErrConflict) {
			return workspaceStartCheck{}, boundaryErr
		}
	}
	// Surface durable drift instead of silently skipping a ready card forever.
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, loadErr := service.store.GetRequirement(context.WithoutCancel(ctx), id)
	if loadErr != nil {
		return workspaceStartCheck{}, loadErr
	}
	if !sameDispatchSnapshot(current, expected) || current.SessionID != "" {
		return workspaceStartCheck{}, dispatchConflict(current, expected, "核对工作区时需求已变化")
	}
	// The filesystem check ran outside submitMu. A sibling may have claimed
	// this workspace or delivered a new baseline while it was in progress.
	settings, loadErr = service.startSettings(ctx, settingsVersion)
	if loadErr != nil {
		return workspaceStartCheck{}, loadErr
	}
	currentAll, loadErr := service.store.ListRequirements(ctx)
	if loadErr != nil {
		return workspaceStartCheck{}, loadErr
	}
	if checkErr := checked.verifyCurrentBaseline(currentAll); checkErr != nil {
		return workspaceStartCheck{}, checkErr
	}
	if !maps.Equal(boundaries, pendingSiblingBoundaries(currentAll, item, latest.CommitSHA)) {
		return workspaceStartCheck{}, fmt.Errorf("%w: 核对期间工作区的执行快照已变化，请重试", ErrConflict)
	}
	if checkErr := service.checkExecutionCapacity(ctx, item, settings, currentAll); checkErr != nil {
		return workspaceStartCheck{}, checkErr
	}
	current.Status, current.LastError = StatusBlocked, err.Error()
	current.CurrentAction = workspaceDriftAction
	current.NextAction = "检查差异；创建无前置依赖的补充需求验收差异，或明确恢复后重新排期"
	current.ProgressNote, current.UpdatedAt = current.CurrentAction, max(service.Now(), current.UpdatedAt+1)
	event := Event{ID: service.newID("evt"), RequirementID: id, Kind: "workspace.drift",
		Message: current.LastError, At: current.UpdatedAt, StepIndex: -1,
		Revision: current.ExecutionRevision, Actor: "scheduler", Progress: current.Progress}
	if saveErr := service.store.SaveRequirementEdit(context.WithoutCancel(ctx), current, expected.UpdatedAt, event); saveErr != nil {
		return workspaceStartCheck{}, saveErr
	}
	service.Notify()
	return workspaceStartCheck{}, err
}

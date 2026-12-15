package requirements

import "context"

func resetPendingActions(item *Requirement) {
	item.ProgressNote, item.CurrentAction, item.NextAction = "", "", ""
	for _, step := range item.Steps {
		if step.Status == "pending" {
			item.NextAction = step.Text
			break
		}
	}
}

// Project from one snapshot. Never persist the transient owner of a workspace
// on a waiting card: the owner may change without a write to that card.
func (s *Service) projectBoardActions(ctx context.Context, items []Requirement) {
	accounts := make(map[stageAccountKey]stageAccountState)
	owners := make(map[string][]*Requirement)
	baselines := make(map[string]*Requirement)
	for i := range items {
		item := &items[i]
		item.WorkspaceBlockedBy, item.ReviewVerdict, item.StageAccountIssue = "", "", ""
		if run := item.activeRun(); run != nil {
			syncStageProjection(item, run)
			item.displayStageFailure(run)
			if item.Status == StatusPaused && item.ProgressNote == run.BlockedReason {
				if summary := stepBlockage(item.pausedSteps(run)); summary != "" {
					item.CurrentAction = summary
				}
			}
		} else if item.Status == StatusReady && item.SessionID == "" && item.StartedAt == 0 &&
			item.LastError == "" && item.CurrentAction == workspaceDriftAction {
			// Older reschedules cleared lastError but retained the drift diagnosis.
			resetPendingActions(item)
		}
		if item.WorkspacePath != "" && item.reservesWorkspace() {
			owners[item.WorkspacePath] = append(owners[item.WorkspacePath], item)
		}
	}
	for i := range items {
		item := &items[i]
		stage := item.nextStage()
		run := item.activeRun()
		if item.canResumeLoop(run) {
			stage = "do"
		} else if item.Workflow != nil && item.Status == StatusBlocked && run != nil && run.Revision == item.ExecutionRevision &&
			run.Stage == "plan" && run.Status == "blocked" && run.SessionID == "" && run.TurnID == "" && run.Requested == item.Workflow.Plan {
			// An older pre-session failure remains blocked, not auto-retryable.
			stage = "plan"
		}
		if item.Status != StatusReady {
			s.projectStageAccount(ctx, item, stage, accounts)
			continue
		}
		if run := item.activeRun(); run != nil && (run.Revision < item.ExecutionRevision || run.Stage == "plan" && run.Status == "completed") {
			latest, known := baselines[item.WorkspacePath]
			if !known {
				latest = latestReviewedWorkspaceVersion(items, item.WorkspacePath)
				baselines[item.WorkspacePath] = latest
			}
			stage = projectPlanBoundary(item, run, latest, stage)
		}
		for _, owner := range owners[item.WorkspacePath] {
			if owner.excludes(item) {
				item.WorkspaceBlockedBy = owner.ID
				item.CurrentAction = "等待同一工作区的「" + owner.Title + "」"
				item.NextAction = "工作区释放后重新核对依赖与验收基线"
				break
			}
		}
		s.projectStageAccount(ctx, item, stage, accounts)
	}
}

// Match startNextStage without running a Git scan or querying a live session.
func projectPlanBoundary(item *Requirement, run *StageRun, latest *Requirement, stage string) string {
	sha, parent, err := run.continuationBoundary()
	baseline := ""
	if latest != nil {
		baseline = latest.CommitSHA
	}
	if err == nil && (sha == "" || baseline == parent) {
		return stage
	}
	if err == nil && latest != nil && canRebasePlan(item, run, latest) {
		item.CurrentAction = "验收基线已变化，等待重新规划"
		item.NextAction = "调度器将核对验收凭证、会话停止状态与工作区内容"
		return "plan"
	}
	item.CurrentAction = "重新规划受阻：工作区交接快照或验收基线已变化"
	item.NextAction = "核对上一轮执行快照与最新验收版本；无法安全交接时请建立后续需求"
	return ""
}

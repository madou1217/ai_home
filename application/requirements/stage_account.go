package requirements

import (
	"context"
	"fmt"
)

// The next unclaimed phase, not the phase that supplied the last receipt.
// A sibling's newer accepted baseline may turn Do back into Plan.
func (item *Requirement) nextStage() string {
	if item.Workflow == nil {
		return ""
	}
	previous := item.activeRun()
	switch {
	case previous == nil && item.Status == StatusReady:
		return "plan"
	case previous != nil && previous.Revision == item.ExecutionRevision && previous.Status == "completed" && previous.Stage == "plan" && item.Status == StatusReady:
		return "do"
	case previous != nil && previous.Status == "completed" && previous.Stage == "do" && item.Status == StatusReview && item.ReviewSnapshot != nil:
		return "review"
	case previous != nil && previous.Status == "completed" && previous.Stage == "review" && item.Status == StatusReview && item.ReviewSnapshot != nil && previous.CandidateSHA != item.ReviewSnapshot.CommitSHA:
		return "review"
	case previous != nil && previous.Revision < item.ExecutionRevision && item.Status == StatusReady:
		return "plan"
	default:
		return ""
	}
}

// A pending renewal is a scheduling skip, not a failed attempt. Only a new
// dispatch can claim work after rechecking the account and all other gates.
func (s *Service) checkStageAccount(ctx context.Context, spec StageAgentSpec) error {
	if s.stageRuntime == nil {
		return ErrUnavailable
	}
	due, err := s.stageRuntime.CheckStageAccount(ctx, spec.Provider, spec.AccountRef)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrUnavailable, err)
	}
	if due {
		s.stageRuntime.RequestStageRenewal(spec.Provider, spec.AccountRef)
		return fmt.Errorf("%w: 正在等待阶段账号续期，尚未领取，请稍后重试", ErrConflict)
	}
	return nil
}

// Deduplicate local point reads only for the duration of one snapshot. A
// disabled account must not consume an attempt or cause automatic fallback.
type stageAccountKey struct{ provider, ref string }
type stageAccountState struct {
	due   bool
	issue string
}

func (s *Service) projectStageAccount(ctx context.Context, item *Requirement, stage string, cache map[stageAccountKey]stageAccountState) {
	if stage == "" || s.stageRuntime == nil {
		return
	}
	spec := item.Workflow.spec(stage)
	key := stageAccountKey{spec.Provider, spec.AccountRef}
	state, found := cache[key]
	if !found {
		due, err := s.stageRuntime.CheckStageAccount(ctx, spec.Provider, spec.AccountRef)
		state.due = due
		if err != nil {
			state.issue = err.Error()
		}
		cache[key] = state
	}
	issue := state.issue
	if state.due && issue == "" {
		// An untried renewal must not cause the scheduler to skip the
		// very preflight that can request it. Blocked runs never auto-retry.
		if item.Status == StatusBlocked {
			issue = "阶段账号待续期核验，请先刷新原生模型目录"
		} else if item.WorkspaceBlockedBy == "" {
			item.CurrentAction = "等待调度器核对阶段账号续期"
		}
	}
	if issue == "" {
		return
	}
	item.StageAccountIssue = stage + " · " + issue
	if item.Status == StatusBlocked {
		item.CurrentAction = issue
		item.NextAction = "账号恢复后核对原阶段记录，纠偏并重新规划"
		return
	}
	if item.WorkspaceBlockedBy == "" {
		item.CurrentAction = "等待阶段账号可用"
		item.NextAction = "核对固定账号后刷新；账号恢复后调度器将重新检查启动条件"
	}
}

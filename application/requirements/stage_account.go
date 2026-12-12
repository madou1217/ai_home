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

func (s *Service) checkStageAccount(ctx context.Context, spec StageAgentSpec) error {
	if s.stageRuntime == nil {
		return ErrUnavailable
	}
	if err := s.stageRuntime.CheckStageAccount(ctx, spec.Provider, spec.AccountRef); err != nil {
		return fmt.Errorf("%w: %s", ErrUnavailable, err)
	}
	return nil
}

// Deduplicate local point reads only for the duration of one snapshot. A
// disabled account must not consume an attempt or cause automatic fallback.
type stageAccountKey struct{ provider, ref string }

func (s *Service) projectStageAccount(ctx context.Context, item *Requirement, stage string, cache map[stageAccountKey]string) {
	if stage == "" || s.stageRuntime == nil {
		return
	}
	spec := item.Workflow.spec(stage)
	key := stageAccountKey{spec.Provider, spec.AccountRef}
	issue, found := cache[key]
	if !found {
		if e := s.stageRuntime.CheckStageAccount(ctx, spec.Provider, spec.AccountRef); e != nil {
			issue = e.Error()
		}
		cache[key] = issue
	}
	if issue == "" {
		return
	}
	item.StageAccountIssue = stage + " · " + issue
	if item.WorkspaceBlockedBy == "" {
		item.CurrentAction = "等待阶段账号可用"
		item.NextAction = "核对固定账号后刷新；账号恢复后调度器将重新检查启动条件"
	}
}

package requirementruntime

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

// The application verifies succession at this historical position. Do not
// call stageRecords: it intentionally only accepts the current active claim.
func (d *WorkDispatcher) ReadHistoricalTools(ctx context.Context, item requirements.Requirement, r requirements.StageRun) (requirements.HistoricalToolEvidence, error) {
	var empty requirements.HistoricalToolEvidence
	c, err := d.stageChat()
	if err != nil {
		return empty, err
	}
	store := c.UnderlyingStore()
	// A linked replan changes future dispatches only. Older commands and
	// rollout files remain owned by the original workspace and account.
	for _, change := range item.Interventions {
		if change.Worktree != nil && r.Revision <= change.FromRevision {
			item.WorkspacePath = change.Worktree.OriginalPath
			break
		}
	}
	owner := d.frozenStageOwner(item, r, r.SessionID)
	mismatch := fmt.Errorf("%w: 缺少与该次执行匹配的完整原生回执", requirements.ErrConflict)
	sess, err := store.GetSession(ctx, owner.sessionID)
	if err != nil || sess == nil || owner.checkSession(sess) != nil {
		return empty, mismatch
	}
	cmd, err := store.GetCommand(ctx, stageCommandID(r))
	if err != nil || cmd == nil || !owner.ownsCommand(cmd, r) || cmd.Result["turnId"] != r.TurnID {
		return empty, mismatch
	}
	tools, err := store.Events.HistoricalStageTools(ctx, sess, cmd, r.NativeThreadID, r.Cursor)
	if err != nil {
		return empty, mismatch
	}
	result := requirements.HistoricalToolEvidence{UnknownCount: tools.UnknownCount, FirstUnknownSeq: tools.FirstUnknownSeq, Pending: tools.Pending, TerminalUnknown: tools.TerminalUnknown}
	if r.Observed != nil && r.Observed.Model == "" {
		result.ModelCheck = d.historicalModelCheck(ctx, item.WorkspacePath, r, tools.Original)
	} else if tools.TerminalUnknown && r.Status == "failed" {
		result.ShellComparison = d.historicalShellComparison(ctx, item.WorkspacePath, r, tools.Original)
	}
	return result, nil
}

// A projection can end before the provider. Compare only after releasing the
// database snapshot, and never route a late native result back to the worker.
func (d *WorkDispatcher) historicalShellComparison(ctx context.Context, workspace string, r requirements.StageRun, src chatruntime.HistoricalStageSource) *requirements.HistoricalShellComparison {
	if src.ShellIDs == nil || r.Observed == nil || src.Model != r.Observed.Model || src.Model != r.Requested.Model || src.Effort != r.Requested.ReasoningEffort ||
		src.EndedAt < r.CreatedAt || r.UpdatedAt < src.EndedAt {
		return nil
	}
	file, target := d.historicalSource(workspace, r, src)
	if file == nil {
		return nil
	}
	defer file.Close()
	// The original stage record must also postdate the native close. Its
	// timestamp alone cannot identify a submission or establish completion.
	target.NotAfter = r.UpdatedAt
	commands := target.CompletedCommands(ctx, file, src.Model, src.Effort)
	if len(commands) == 0 {
		return nil
	}
	comparison := &requirements.HistoricalShellComparison{NativeCompleted: len(commands)}
	for id, at := range commands {
		if _, found := src.ShellIDs[id]; !found {
			comparison.Missing++
			if at > src.EndedAt {
				comparison.MissingAfterTerminal++
			}
		}
	}
	// A partial native history must not hide known timeline entries.
	if comparison.NativeCompleted-comparison.Missing != len(src.ShellIDs) {
		return nil
	}
	return comparison
}

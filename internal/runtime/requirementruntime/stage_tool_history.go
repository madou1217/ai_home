package requirementruntime

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/application/requirements"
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
	}
	return result, nil
}

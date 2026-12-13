package requirements

import (
	"fmt"
	"slices"
)

// StageSessionOrigin identifies the claim that created this particular session.
// A parent link alone is not permission to use the parent's session: handoffs,
// replans and independent review retries all start fresh sessions.
func (item *Requirement) StageSessionOrigin(r StageRun) (string, error) {
	i := len(item.StageRuns) - 1
	if item.ID == "" || item.Workflow == nil || i < 0 || r.ID == "" || r.ID != item.ActiveStageRunID ||
		r.Revision < 1 || r.Revision != item.ExecutionRevision || r.Generation < 1 || r.Attempt < 1 ||
		r.Requested.Provider != "codex" || r.Requested != item.Workflow.spec(r.Stage) {
		return "", fmt.Errorf("%w: 当前需求修订、阶段或执行配置不匹配", ErrConflict)
	}
	last := &item.StageRuns[i]
	if last.ID != r.ID || last.Revision != r.Revision || last.Stage != r.Stage || last.Requested != r.Requested ||
		last.Generation != r.Generation || last.Attempt != r.Attempt || last.ParentRunID != r.ParentRunID ||
		last.SessionID != r.SessionID || last.TurnID != r.TurnID || last.NativeThreadID != r.NativeThreadID ||
		last.CandidateSHA != r.CandidateSHA || last.ControlIntent != r.ControlIntent || last.Status != r.Status ||
		last.Cursor != r.Cursor || !slices.Equal(last.Subagents, r.Subagents) {
		return "", fmt.Errorf("%w: 阶段记录与当前执行凭证不匹配", ErrConflict)
	}
	if r.Stage == "review" && (item.ReviewSnapshot == nil || item.ReviewSnapshot.Revision != r.Revision ||
		r.CandidateSHA == "" || item.ReviewSnapshot.CommitSHA != r.CandidateSHA) {
		return "", fmt.Errorf("%w: 当前固定审核候选不匹配", ErrConflict)
	}
	for last.Generation > 1 {
		if i == 0 {
			return "", fmt.Errorf("%w: 缺少阶段的上一次执行记录", ErrConflict)
		}
		i--
		parent := &item.StageRuns[i]
		if parent.ID == "" || parent.ID == last.ID || parent.ID != last.ParentRunID || parent.Revision != last.Revision ||
			parent.Stage != last.Stage || parent.Requested != last.Requested || parent.CandidateSHA != last.CandidateSHA ||
			parent.Generation != last.Generation-1 || parent.Attempt != last.Attempt-1 || parent.Attempt < 1 ||
			parent.ControlIntent != "" || parent.SessionID == "" || parent.TurnID == "" {
			return "", fmt.Errorf("%w: 阶段续跑的来源不匹配", ErrConflict)
		}
		authorized := func(action string) bool {
			return slices.ContainsFunc(parent.ControlReceipts, func(receipt StageControlReceipt) bool {
				return receipt.Action == action && receipt.ResultRunID == last.ID && receipt.RequestID != "" && receipt.Digest != ""
			})
		}
		if last.Stage == "review" && (parent.Status == "failed" || parent.Status == "blocked") && authorized("retry-review") {
			return last.ID, nil
		}
		resume := parent.Status == "paused" && authorized("resume")
		loop := item.Mode == ModeLoop && last.Stage == "do" && parent.Status == "completed" &&
			parent.BoundaryTurnID == parent.TurnID && parent.BoundarySHA != "" && parent.BoundarySHA == last.InputBoundarySHA
		if (!resume && !loop) || parent.SessionID != last.SessionID || parent.TurnID == last.TurnID {
			return "", fmt.Errorf("%w: 缺少原会话续跑的授权或独立轮次", ErrConflict)
		}
		last = parent
	}
	return last.ID, nil
}

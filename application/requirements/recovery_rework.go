package requirements

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// A first-workspace card has no accepted LOCAL parent even after rework.
// Only a chain of same-owner, independently rejected candidates can bridge
// the initial clean publication to a later read-only Plan. No moves, retries,
// unconfirmed contributors or changes of workflow are inferred here.
func reworkPlanInput(item Requirement, r StageRun) bool {
	if r.Stage != "plan" || r.Revision < 2 || r.Revision != item.ExecutionRevision || item.Workflow == nil ||
		!item.RequirePublishedDeps || len(item.DependsOn) == 0 || item.StageWorktree() != nil || item.Parallel ||
		r.InputBoundaryParent != "" || r.ID == "" || r.ID != item.ActiveStageRunID || r.Attempt != 1 || r.Generation != 1 ||
		len(item.Interventions) != r.Revision-1 || len(item.StageRuns) != 3*len(item.Interventions)+1 {
		return false
	}
	parent, input := "", item.StageRuns[0].InputBoundarySHA
	if !publicationSHA.MatchString(input) {
		return false
	}
	seen := make(map[string]bool)
	for n, change := range item.Interventions {
		group := item.StageRuns[3*n:][:3]
		for j, stage := range []string{"plan", "do", "review"} {
			x := &group[j]
			if x.Stage != stage || x.Revision != n+1 || x.ID == "" || x.ParentRunID != parent || x.InputBoundarySHA != input ||
				x.InputBoundaryParent != "" || x.BoundaryParent != "" || x.Generation != 1 || x.Attempt != 1 || x.Status != "completed" ||
				len(x.Subagents) != 0 || x.ControlIntent != "" || x.Recovery != nil || x.DeferredLoopID != "" ||
				x.Requested != item.Workflow.spec(stage) || x.verifyIdentity() != nil || x.SessionID != StageSessionID(x.ID) {
				return false
			}
			for _, id := range []string{x.ID, x.SessionID, x.TurnID, x.NativeThreadID} {
				if seen[id] {
					return false
				}
				seen[id] = true
			}
			parent = x.ID
			switch stage {
			case "plan":
				if x.BoundarySHA != "" || x.BoundaryTurnID != "" || x.CandidateSHA != "" || x.Verdict != "" || len(x.ControlReceipts) != 0 {
					return false
				}
			case "do":
				if x.verifyDoExit() != nil || x.CandidateSHA != "" || x.Verdict != "" || len(x.ControlReceipts) != 0 {
					return false
				}
				input = x.BoundarySHA
			case "review":
				if x.BoundaryTurnID != "" || x.BoundarySHA != input || x.CandidateSHA != input || x.Verdict != "changes_requested" || !reworkReceipt(*x, change) {
					return false
				}
			}
		}
	}
	return r.ParentRunID == parent && r.InputBoundarySHA == input && !seen[r.ID]
}

func reworkReceipt(review StageRun, change Intervention) bool {
	if len(review.ControlReceipts) != 1 || change.Type != "rework" || change.Author != "user" || change.TargetStepIndex != 0 ||
		change.FromRevision != review.Revision || change.ToRevision != review.Revision+1 || strings.TrimSpace(change.Message) == "" ||
		change.CreatedAt < review.CreatedAt || change.CreatedAt > review.UpdatedAt || strings.TrimSpace(change.RequestID) == "" {
		return false
	}
	c := review.ControlReceipts[0]
	if c.RequestID != strings.TrimSpace(change.RequestID) || c.ResultRunID != review.ID || c.Action != "replan" {
		return false
	}
	for _, target := range []*int{nil, &change.TargetStepIndex} {
		payload, _ := json.Marshal(StageControlInput{TargetStepIndex: target, ExpectedRevision: review.Revision, Instruction: change.Message, RequestID: change.RequestID})
		if c.Digest == fmt.Sprintf("%x", sha256.Sum256(payload)) {
			return true
		}
	}
	return false
}

func publishedRecoveryInput(item Requirement, r StageRun) bool {
	return firstPublishedInput(item, r) || reworkPlanInput(item, r)
}

type reworkCheckpointReader interface {
	VerifyReworkCheckpoint(context.Context, Requirement, string, string) error
}

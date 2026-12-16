package requirements

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// ReviewComparison is comparison material only, never a candidate for approval.
type ReviewComparison struct {
	Revision  int
	CommitSHA string
}

// PriorReviewCandidates follows the persisted handoffs, never a SHA in a
// prompt or another card's history. Reworked snapshots are siblings, not Git
// ancestors. Keep the most recent eight to bound each isolated checkout.
func (item *Requirement) PriorReviewCandidates(current StageRun) []ReviewComparison {
	if !current.ReviewHistory || current.Stage != "review" || current.ID != item.ActiveStageRunID ||
		current.Revision != item.ExecutionRevision || item.Workflow == nil {
		return nil
	}
	return item.reviewComparisons(current.BoundaryParent)
}

// Start with the latest persisted run. Before a claim this is the completed
// Do (or the review being retried); afterwards it is the new Review itself.
func (item *Requirement) reviewComparisons(base string) []ReviewComparison {
	var history []ReviewComparison
	for i := len(item.StageRuns) - 2; i >= 0 && len(history) < 8; i-- {
		r, child := item.StageRuns[i], item.StageRuns[i+1]
		if r.ID == "" || child.ParentRunID != r.ID || r.InputBoundaryParent != base ||
			r.Revision < 1 || r.Revision > child.Revision || child.Revision-r.Revision > 1 ||
			r.Requested.AccountRef == "" || r.Requested.AccountRef != item.Workflow.spec(r.Stage).AccountRef {
			break
		}
		if r.Revision != child.Revision && r.Stage == "review" {
			if child.Stage != "plan" || child.Revision != r.Revision+1 || child.InputBoundarySHA != r.CandidateSHA ||
				r.Status != "completed" || r.Verdict != "changes_requested" || r.ControlIntent != "" ||
				!item.ownedComparisonRun(&item.StageRuns[i]) ||
				!slices.ContainsFunc(r.ControlReceipts, func(c StageControlReceipt) bool {
					return c.Action == "replan" && c.ResultRunID == r.ID && c.RequestID != "" && c.Digest != ""
				}) {
				break
			}
			do := reviewDo(item.StageRuns[:i+1], r.ID, r.Revision, r.CandidateSHA)
			if do == nil || do.BoundarySHA != r.CandidateSHA || do.sharesExecution(&r) ||
				do.Requested.AccountRef != item.Workflow.Do.AccountRef || !item.ownedComparisonRun(do) {
				break
			}
			history = append(history, ReviewComparison{Revision: r.Revision, CommitSHA: r.CandidateSHA})
		}
	}
	return history
}

func (item *Requirement) ownedComparisonRun(run *StageRun) bool {
	if run.verifyIdentity() != nil {
		return false
	}
	for i := len(item.StageRuns) - 1; i >= 0; i-- {
		if &item.StageRuns[i] == run {
			_, err := item.sessionOriginAt(i)
			return err == nil
		}
	}
	return false
}

// Do not consume a claim for a checkout that cannot be created. In particular,
// a pre-session failure would have no native identity to authorize retry-review.
func (s *Service) checkReviewHistory(ctx context.Context, item Requirement) error {
	if item.Workflow == nil || item.ReviewSnapshot == nil || item.activeRun() == nil {
		return ErrConflict
	}
	history := item.reviewComparisons(item.activeRun().BoundaryParent)
	if len(history) == 0 {
		return nil
	}
	reader, ok := s.submitter.(stageSnapshotReader)
	if !ok {
		return ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	for _, old := range history {
		snap, err := reader.DescribeReviewSnapshot(bounded, item, old.CommitSHA, item.ReviewSnapshot.BaseSHA)
		if err != nil {
			return fmt.Errorf("历史审核 R%d 尚不可读取，未领取新审核：%w", old.Revision, err)
		}
		if snap.BaseSHA != item.ReviewSnapshot.BaseSHA || snap.CommitSHA != old.CommitSHA || !publicationSHA.MatchString(snap.TreeSHA) {
			return fmt.Errorf("%w: 历史审核 R%d 不属于当前比较基线，未领取新审核", ErrConflict, old.Revision)
		}
	}
	return nil
}

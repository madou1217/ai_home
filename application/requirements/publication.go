package requirements

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// SourcePublisher inspects the repository and atomically creates publication refs
// only when a timestamp is supplied. A previously prepared receipt is authoritative.
type SourcePublisher interface {
	SourcePublication(context.Context, Requirement, SourcePublication, int64) (SourcePublication, error)
}

var publicationID = regexp.MustCompile("^[A-Za-z0-9_-]{1,96}$")
var publicationSHA = regexp.MustCompile("^([0-9a-f]{40}|[0-9a-f]{64})$")

func (service *Service) publicationPlan(ctx context.Context, item Requirement) (SourcePublication, error) {
	if (item.Status != StatusDone && item.Status != StatusArchived) || item.SubmittedAt <= 0 ||
		item.ExecutionRevision <= 0 || item.ReviewedRevision != item.ExecutionRevision || item.ReviewedAt <= 0 ||
		strings.TrimSpace(item.ReviewSummary) == "" || item.ReviewedCommitSHA != item.CommitSHA {
		return SourcePublication{}, fmt.Errorf("%w: 只可发布已审核并保存的版本", ErrConflict)
	}
	snapshot := item.ReviewSnapshot
	if snapshot == nil || snapshot.CreatedAt <= 0 || snapshot.Revision != item.ExecutionRevision ||
		snapshot.CommitSHA != item.CommitSHA || !publicationSHA.MatchString(item.CommitSHA) || !publicationSHA.MatchString(snapshot.TreeSHA) {
		return SourcePublication{}, fmt.Errorf("%w: 当前修订缺少完整审核快照", ErrConflict)
	}
	if err := stageApproval(&item, snapshot.CommitSHA); err != nil {
		return SourcePublication{}, err
	}
	if !hasSourceReceipt(item) {
		if err := service.verifyContributors(ctx, &item, -1); err != nil {
			return SourcePublication{}, err
		}
	}
	if err := executionEvidence(item); err != nil {
		return SourcePublication{}, err
	}
	if err := service.loopReviewEvidence(ctx, item); err != nil {
		return SourcePublication{}, err
	}
	for _, entry := range item.Interventions {
		if entry.Status == "pending" {
			return SourcePublication{}, fmt.Errorf("%w: 当前修订有未完成纠偏", ErrConflict)
		}
	}
	workspace, err := NormalizeWorkspacePath(item.WorkspacePath)
	if err != nil || workspace == "" || !publicationID.MatchString(item.ID) {
		return SourcePublication{}, fmt.Errorf("%w: 无效工作区或需求标识", ErrConflict)
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(workspace)))
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%s", workspace, item.ID, item.ExecutionRevision, item.CommitSHA)
	operation := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	plan := SourcePublication{
		SourceRef:    fmt.Sprintf("refs/heads/aih/requirements/%s/%s-r%d-%s", scope, item.ID, item.ExecutionRevision, item.CommitSHA[:12]),
		SourceCommit: item.CommitSHA, SourceTree: snapshot.TreeSHA, CandidateSHA: item.CommitSHA,
		Revision: item.ExecutionRevision, OperationID: operation, ReceiptRef: "refs/aih/publications/" + scope + "/" + operation,
	}
	if saved := item.Publication; saved != nil {
		plan.PublishedAt = saved.PublishedAt
		if plan != *saved || saved.PublishedAt <= 0 {
			return SourcePublication{}, fmt.Errorf("%w: 已记录的发布回执与审核快照不一致", ErrConflict)
		}
	}
	return plan, nil
}

// PlanPublication is read-only, including when a Git receipt exists but DB persistence was interrupted.
func (service *Service) PlanPublication(ctx context.Context, id string) (SourcePublication, error) {
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return SourcePublication{}, err
	}
	plan, err := service.publicationPlan(ctx, item)
	if err != nil {
		return SourcePublication{}, err
	}
	publisher, ok := service.submitter.(SourcePublisher)
	if !ok {
		return SourcePublication{}, fmt.Errorf("%w: 源码发布器未配置", ErrUnavailable)
	}
	inspectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return publisher.SourcePublication(inspectCtx, item, plan, 0)
}

func (service *Service) PublishSource(ctx context.Context, id string, expectedRevision int, expectedSHA string) (Requirement, error) {
	return service.PublishSourcePlan(ctx, id, expectedRevision, expectedSHA, nil)
}

// PublishSourcePlan also checks the workspace-bound operation before touching Git.
func (service *Service) PublishSourcePlan(ctx context.Context, id string, expectedRevision int, expectedSHA string, expectedOperationID *string) (Requirement, error) {
	unlock := service.lockExecution(id)
	defer unlock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return Requirement{}, err
	}
	plan, err := service.publicationPlan(ctx, item)
	if err != nil {
		return Requirement{}, err
	}
	if expectedOperationID != nil && *expectedOperationID != plan.OperationID {
		return Requirement{}, fmt.Errorf("%w: 源码交付计划已变化，请重新核对原工作区与分支", ErrConflict)
	}
	if expectedRevision != plan.Revision || expectedSHA != plan.CandidateSHA {
		return Requirement{}, fmt.Errorf("%w: 请以当前审核修订和完整快照 SHA 确认发布", ErrConflict)
	}
	publisher, ok := service.submitter.(SourcePublisher)
	if !ok {
		return Requirement{}, fmt.Errorf("%w: 源码发布器未配置", ErrUnavailable)
	}
	createAt := service.Now()
	if item.Publication != nil {
		createAt = 0
	}
	publishCtx, cancelPublish := context.WithTimeout(ctx, 45*time.Second)
	receipt, err := publisher.SourcePublication(publishCtx, item, plan, createAt)
	cancelPublish()
	if err != nil {
		return Requirement{}, err
	}
	expected := plan
	expected.PublishedAt = receipt.PublishedAt
	if receipt.PublishedAt <= 0 || receipt != expected || (plan.PublishedAt != 0 && plan.PublishedAt != receipt.PublishedAt) {
		return Requirement{}, fmt.Errorf("%w: Git 发布回执与审核快照不一致", ErrConflict)
	}
	// Git is durable before the DB update. Retries recover the original timestamp and event.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	current, err := service.store.GetRequirement(persist, id)
	if err != nil {
		return Requirement{}, err
	}
	latest, err := service.publicationPlan(persist, current)
	if err != nil {
		return Requirement{}, err
	}
	latest.PublishedAt = receipt.PublishedAt
	if latest != receipt {
		return Requirement{}, fmt.Errorf("%w: 需求版本在发布时已变化", ErrConflict)
	}
	if current.Publication != nil {
		if *current.Publication == receipt {
			return current, nil
		}
		return Requirement{}, fmt.Errorf("%w: 已存在不同发布回执", ErrConflict)
	}
	version := current.UpdatedAt
	current.Publication, current.UpdatedAt = &receipt, max(service.Now(), version+1)
	event := Event{ID: "evt_pub_" + receipt.OperationID, RequirementID: id, Kind: "source.published", Message: "已创建源码版本分支 " + receipt.SourceRef + "，提交 " + receipt.SourceCommit,
		At: receipt.PublishedAt, StepIndex: -1, Revision: receipt.Revision, Actor: "user", ActorSource: ActorSourceFromContext(ctx), ReviewRunID: approvedReviewRunID(current), Progress: current.Progress}
	if err := service.store.SaveRequirementEdit(persist, current, version, event); err != nil {
		saved, again := service.store.GetRequirement(persist, id)
		if again == nil && saved.Publication != nil && *saved.Publication == receipt {
			return saved, nil
		}
		return Requirement{}, err
	}
	service.Notify()
	return current, nil
}

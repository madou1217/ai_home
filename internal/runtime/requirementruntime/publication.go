package requirementruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

type publicationReceipt struct {
	Workspace     string `json:"workspace"`
	RequirementID string `json:"requirementId"`
	requirements.SourcePublication
}

func (submitter *CheckpointSubmitter) SourcePublication(ctx context.Context, item requirements.Requirement, plan requirements.SourcePublication, createAt int64) (requirements.SourcePublication, error) {
	if submitter == nil || submitter.open == nil {
		return requirements.SourcePublication{}, fmt.Errorf("%w: 无法打开 Git 仓库", requirements.ErrUnavailable)
	}
	workspace, err := requirements.NormalizeWorkspacePath(item.WorkspacePath)
	if err != nil {
		return requirements.SourcePublication{}, err
	}
	opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	git, err := submitter.open(opCtx, workspace)
	if err != nil {
		return requirements.SourcePublication{}, err
	}
	if git == nil {
		return requirements.SourcePublication{}, fmt.Errorf("%w: 当前工作区无法读取 Git 仓库", requirements.ErrUnavailable)
	}
	binding := publicationReceipt{Workspace: workspace, RequirementID: item.ID, SourcePublication: plan}
	binding.PublishedAt = createAt
	payload, err := json.Marshal(binding)
	if err != nil {
		return requirements.SourcePublication{}, err
	}
	target := chatruntime.PublicationTarget{SourceRef: plan.SourceRef, ReceiptRef: plan.ReceiptRef, Commit: plan.SourceCommit, Tree: plan.SourceTree, OperationID: plan.OperationID}
	raw, err := git.Publication(opCtx, target, payload, createAt)
	if errors.Is(err, chatruntime.ErrPublicationConflict) {
		return requirements.SourcePublication{}, fmt.Errorf("%w: Git 候选对象、源码分支或回执不匹配", requirements.ErrConflict)
	}
	if err != nil {
		return requirements.SourcePublication{}, err
	}
	if len(raw) == 0 {
		if createAt != 0 || plan.PublishedAt != 0 {
			return requirements.SourcePublication{}, fmt.Errorf("%w: 已记录的 Git 源码分支或回执缺失", requirements.ErrConflict)
		}
		return plan, nil
	}
	var existing publicationReceipt
	if err := json.Unmarshal(raw, &existing); err != nil {
		return requirements.SourcePublication{}, fmt.Errorf("%w: Git 发布回执损坏", requirements.ErrConflict)
	}
	binding.PublishedAt = existing.PublishedAt
	if existing != binding || existing.PublishedAt <= 0 || (plan.PublishedAt != 0 && plan.PublishedAt != existing.PublishedAt) {
		return requirements.SourcePublication{}, fmt.Errorf("%w: Git 发布回执没有完整绑定当前需求", requirements.ErrConflict)
	}
	return existing.SourcePublication, nil
}

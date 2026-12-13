package requirementruntime

import (
	"context"
	"fmt"
	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"slices"
)

func (d *WorkDispatcher) stageChat() (*chatruntime.Service, error) {
	c, ok := d.Chat.(*chatruntime.Service)
	if !ok || c == nil {
		return nil, fmt.Errorf("%w: 本地原生 Codex 会话服务不可用", requirements.ErrUnavailable)
	}
	return c, nil
}
func (d *WorkDispatcher) StageCatalog(ctx context.Context, provider, ref string) (requirements.StageCatalog, error) {
	if provider != "codex" || !chatruntime.IsPublicAccountRef(ref) {
		return requirements.StageCatalog{}, fmt.Errorf("%w: 需要明确的本地原生 Codex 账号", requirements.ErrInvalid)
	}
	if err := d.prepareStageAccount(ctx, provider, ref); err != nil {
		return requirements.StageCatalog{}, fmt.Errorf("%w: %s", requirements.ErrUnavailable, err)
	}
	c, e := d.stageChat()
	if e != nil {
		return requirements.StageCatalog{}, e
	}
	models, e := c.RequirementStageCatalog(ctx, ref)
	if e != nil {
		if issue, ok := chatruntime.AsRuntimeError(e); ok {
			switch issue.Code {
			case "native_account_disabled", "native_model_account_disabled":
				return requirements.StageCatalog{}, fmt.Errorf("%w: 固定的 Codex 账号已禁用，请核对账号状态后刷新原生目录（%s）", requirements.ErrUnavailable, issue.Code)
			case "native_account_not_found", "native_model_account_not_found":
				return requirements.StageCatalog{}, fmt.Errorf("%w: 找不到固定的 Codex 账号，请核对账号绑定（%s）", requirements.ErrUnavailable, issue.Code)
			}
			return requirements.StageCatalog{}, fmt.Errorf("%w: 本地账号原生目录不可用：%s", requirements.ErrUnavailable, issue.Code)
		}
		return requirements.StageCatalog{}, fmt.Errorf("%w: 无法读取固定账号的原生模型目录", requirements.ErrUnavailable)
	}
	if len(models) == 0 {
		return requirements.StageCatalog{}, fmt.Errorf("%w: 账号无已确认模型目录", requirements.ErrUnavailable)
	}
	out := requirements.StageCatalog{Provider: provider, AccountRef: ref, Source: "codex.model/list", ServiceTiers: []string{"default", "fast"}}
	for _, model := range models {
		out.Models = append(out.Models, requirements.StageCatalogModel(model))
	}
	return out, nil
}
func stageSessionID(r requirements.StageRun) string {
	if r.SessionID != "" {
		return r.SessionID
	}
	return chatruntime.BranchSessionID("requirement-stage:" + r.ID)
}
func stageCommandID(r requirements.StageRun) string { return "requirement-stage:" + r.ID + ":turn" }
func (d *WorkDispatcher) StartStage(ctx context.Context, item requirements.Requirement, r requirements.StageRun, prompt string) (requirements.StageObservation, error) {
	var out requirements.StageObservation
	c, e := d.stageChat()
	if e != nil {
		return out, e
	}
	spec := r.Requested
	catalog, e := d.StageCatalog(ctx, spec.Provider, spec.AccountRef)
	if e != nil {
		return out, e
	}
	chosen := slices.IndexFunc(catalog.Models, func(m requirements.StageCatalogModel) bool { return m.ID == spec.Model })
	if chosen < 0 || !slices.Contains(catalog.Models[chosen].SupportedEfforts, spec.ReasoningEffort) || !slices.Contains(catalog.ServiceTiers, spec.ServiceTier) {
		return out, fmt.Errorf("%w: 明确指定的模型、推理强度或档位不可用", requirements.ErrInvalid)
	}
	projectPath := item.WorkspacePath
	if r.Stage == "review" && r.SessionID == "" {
		projectPath, e = d.stageReviewDirectory(ctx, item, r)
		if e != nil {
			return out, e
		}
		prompt += "\n当前目录是固定候选的独立检出。可以使用只读 shell/git 读取完整文件；候选与比较基线分别为 refs/aih/candidate 与 refs/aih/base（如有）。"
	}
	mode := requirementExecutionApprovalMode
	if r.Stage != "do" {
		mode = "plan"
	}
	sid := stageSessionID(r)
	if r.SessionID == "" {
		binding := map[string]any{"requirementId": item.ID, "stage": r.Stage, "accountRef": spec.AccountRef, "model": spec.Model, "reasoningEffort": spec.ReasoningEffort, "serviceTier": spec.ServiceTier, "developerInstructions": spec.DeveloperInstructions, "approvalMode": mode}
		sess, e := c.CreateSession(ctx, chatruntime.CreateSessionInput{SessionID: sid, Provider: spec.Provider, ExecutionAccountRef: spec.AccountRef, ProjectPath: projectPath, Policy: map[string]any{"title": spec.Name + " · " + item.Title, "model": spec.Model, "reasoningEffort": spec.ReasoningEffort, "serviceTier": spec.ServiceTier, "approvalMode": mode, "requirementStage": binding}})
		if e != nil {
			return out, e
		}
		if sess.SessionID != sid || sess.ExecutionAccountRef != spec.AccountRef {
			return out, fmt.Errorf("阶段会话账号绑定不一致")
		}
	}
	sess, e := c.Store().RequireSession(ctx, sid)
	if e != nil {
		return out, e
	}
	bound, _ := sess.RuntimeBinding["requirementStage"].(map[string]any)
	if sess.ExecutionAccountRef != spec.AccountRef || str(bound["stage"]) != r.Stage || str(bound["requirementId"]) != item.ID || sess.ActiveTurn != nil || sess.State != "idle" {
		return out, fmt.Errorf("%w: 原生会话绑定或空闲状态不匹配", requirements.ErrConflict)
	}
	if r.Stage == "review" {
		if item.ReviewSnapshot == nil || item.ReviewSnapshot.CommitSHA != r.CandidateSHA {
			return out, fmt.Errorf("%w: 固定候选已变化", requirements.ErrConflict)
		}
		if e = verifyStageReviewDirectory(ctx, sess.ProjectPath, r.CandidateSHA, item.ReviewSnapshot.BaseSHA); e != nil {
			return out, e
		}
	}
	out.SessionID = sid
	out.Resolved = &requirements.StageIdentity{Provider: "codex", AccountRef: sess.ExecutionAccountRef, Model: catalog.Models[chosen].ID, ReasoningEffort: spec.ReasoningEffort, ServiceTier: spec.ServiceTier, EvidenceSource: "codex.model/list + canonical session"}
	result, e := c.DispatchRequirementStageCommand(ctx, sid, map[string]any{"commandId": stageCommandID(r), "type": "turn.submit", "payload": turnPayload(prompt, spec.Model, spec.ReasoningEffort, spec.ServiceTier)})
	if e != nil {
		// The canonical command can already be durable when the caller loses the RPC response.
		// Keep the original claim observable; the watchdog never submits the command again.
		out.State = "queued"
		return out, nil
	}
	out.TurnID = str(result["turnId"])
	return out, nil
}

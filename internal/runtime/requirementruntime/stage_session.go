package requirementruntime

import (
	"context"
	"fmt"
	"slices"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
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
func stageCommandID(r requirements.StageRun) string { return "requirement-stage:" + r.ID + ":turn" }
func (d *WorkDispatcher) StartStage(ctx context.Context, item requirements.Requirement, r requirements.StageRun, prompt string) (requirements.StageObservation, error) {
	var out requirements.StageObservation
	owner, e := d.stageOwner(item, r)
	if e != nil {
		return out, e
	}
	if r.Status != "queued" || r.ControlIntent != "" || r.TurnID != "" || r.NativeThreadID != "" || len(r.Subagents) != 0 {
		return out, fmt.Errorf("%w: 当前阶段不可重新派发", requirements.ErrConflict)
	}
	c, e := d.stageChat()
	if e != nil {
		return out, e
	}
	prior, e := c.Store().GetCommand(ctx, stageCommandID(r))
	if e != nil {
		return out, e
	}
	if prior != nil {
		if !owner.ownsCommand(prior, r) {
			return out, fmt.Errorf("%w: 原生指令不属于当前阶段会话", requirements.ErrConflict)
		}
		// Reconcile outside the dispatch lock. Replaying a historical receipt
		// must never grant live loop continuation or submit a second turn.
		out.State = "queued"
		return out, nil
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
	if r.Stage == "review" && r.SessionID == "" {
		_, e = d.stageReviewDirectory(ctx, item, r, owner)
		if e != nil {
			return out, e
		}
		prompt += "\n当前目录是固定候选的独立检出。可以使用只读 shell/git 读取完整文件；候选与比较基线分别为 refs/aih/candidate 与 refs/aih/base（如有）。"
		for _, old := range item.PriorReviewCandidates(r) {
			prompt += fmt.Sprintf("\n同卡历史退回候选 R%d：%s（%s），仅用于核对修订差异，不能替代当前候选或作为验收依据。", old.Revision, old.CommitSHA, historyRef(old.Revision))
		}
	}
	sid := owner.sessionID
	if r.SessionID == "" {
		_, e := c.CreateSession(ctx, chatruntime.CreateSessionInput{SessionID: sid, Provider: spec.Provider, ExecutionAccountRef: spec.AccountRef, ProjectPath: owner.projectPath, Policy: map[string]any{"title": spec.Name + " · " + item.Title, "model": spec.Model, "reasoningEffort": spec.ReasoningEffort, "serviceTier": spec.ServiceTier, "approvalMode": owner.mode, "requirementStage": owner.binding}})
		if e != nil {
			return out, e
		}
	}
	sess, e := c.Store().RequireSession(ctx, sid)
	if e != nil {
		return out, e
	}
	if e = owner.checkSession(sess); e != nil {
		return out, e
	}
	if sess.ActiveTurn != nil || sess.State != "idle" {
		return out, fmt.Errorf("%w: 原生会话绑定或空闲状态不匹配", requirements.ErrConflict)
	}
	if r.SessionID != "" && !owner.canContinue(sess) {
		return out, fmt.Errorf("%w: 无法确认续跑会话的原生线程与父轮次", requirements.ErrConflict)
	}
	if r.Stage == "review" {
		if e = verifyStageReviewDirectory(ctx, sess.ProjectPath, item, r); e != nil {
			return out, e
		}
	}
	out.SessionID = sid
	out.Resolved = &requirements.StageIdentity{Provider: "codex", AccountRef: sess.ExecutionAccountRef, Model: catalog.Models[chosen].ID, ReasoningEffort: spec.ReasoningEffort, ServiceTier: spec.ServiceTier, EvidenceSource: "codex.model/list + canonical session"}
	result, e := c.DispatchRequirementStageCommand(ctx, sid, map[string]any{"commandId": stageCommandID(r), "type": "turn.submit", "payload": turnPayload(prompt, spec.Model, spec.ReasoningEffort, spec.ServiceTier)})
	// Only a fresh actor receipt authorizes a live loop. In all other cases
	// the watchdog observes the durable command and never resubmits it.
	receipt, _ := result["result"].(map[string]any)
	if e == nil && result["duplicate"] == false && result["sessionId"] == sid && result["commandId"] == stageCommandID(r) &&
		receipt["state"] == "running" && str(receipt["runId"]) != "" && str(receipt["turnId"]) != "" {
		out.TurnID = str(receipt["turnId"])
		out.Submitted = true
	} else {
		out.State = "queued"
	}
	return out, nil
}

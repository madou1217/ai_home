package requirements

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type StageControlInput struct {
	// Never accepted from HTTP. Only the scheduler can consume this exact decision.
	autoLoopID          string
	Recovery            *StageRecoveryInput `json:"recovery,omitempty"`
	Workflow            *WorkflowConfig     `json:"workflow,omitempty"`
	TargetStepIndex     *int                `json:"targetStepIndex,omitempty"`
	ExpectedRevision    int                 `json:"expectedRevision"`
	ExpectedSnapshotSHA string              `json:"expectedSnapshotSha,omitempty"`
	Instruction         string              `json:"instruction,omitempty"`
	RequestID           string              `json:"requestId,omitempty"`
	Worktree            *StageWorktree      `json:"worktree,omitempty"`
}

func (s *Service) ControlStage(ctx context.Context, id, runID, action string, in StageControlInput) (Requirement, StageRun, error) {
	if s.stageRuntime == nil {
		return Requirement{}, StageRun{}, ErrUnavailable
	}
	unlock := s.lockExecution(id)
	defer unlock()
	s.submitMu.Lock()
	item, err := s.store.GetRequirement(ctx, id)
	if err != nil {
		s.submitMu.Unlock()
		if in.Recovery != nil {
			err = recoveryReadError(err)
		}
		return item, StageRun{}, err
	}
	if len(in.RequestID) > 160 {
		s.submitMu.Unlock()
		return item, StageRun{}, ErrInvalid
	}
	payload, _ := json.Marshal(in)
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	requestID := strings.TrimSpace(in.RequestID)
	if requestID == "" {
		requestID = action + "_" + digest
	}
	r := item.activeRun()
	if (in.Recovery != nil || in.Worktree != nil) && action != "replan" {
		s.submitMu.Unlock()
		return item, StageRun{}, ErrInvalid
	}
	if r != nil && r.ID == runID && r.Status == StageOutcomeUnknown && in.Recovery == nil {
		s.submitMu.Unlock()
		return item, *r, fmt.Errorf("%w: 阶段结果待核对，不能停止、继续或重新派发", ErrConflict)
	}
	for _, prior := range item.StageRuns {
		if prior.ID != runID || prior.Revision != in.ExpectedRevision {
			continue
		}
		for _, receipt := range prior.ControlReceipts {
			if receipt.RequestID != requestID {
				continue
			}
			if receipt.Digest != digest || receipt.Action != action || prior.Unconfirmed != nil && action != "replan" {
				s.submitMu.Unlock()
				return item, prior, fmt.Errorf("%w: 操作标识已用于其他请求", ErrConflict)
			}
			if r != nil && r.ID == prior.ID && r.ControlIntent == action {
				break
			}
			for _, result := range item.StageRuns {
				if result.ID == receipt.ResultRunID {
					s.submitMu.Unlock()
					return item, result, nil
				}
			}
		}
	}
	record := func(source *StageRun, result string) {
		receipt := StageControlReceipt{RequestID: requestID, Action: action, Digest: digest, ResultRunID: result}
		if action == "resume" {
			receipt.InstructionFormat = "raw-v1"
		}
		source.ControlReceipts = append(source.ControlReceipts, receipt)
	}
	if r == nil || r.ID != runID || r.Revision != in.ExpectedRevision || r.Revision != item.ExecutionRevision || item.Status == StatusDone || item.Status == StatusArchived {
		s.submitMu.Unlock()
		return item, StageRun{}, fmt.Errorf("%w: 阶段或修订已变化", ErrConflict)
	}
	fail := func(message string) (Requirement, StageRun, error) {
		s.submitMu.Unlock()
		return item, *r, fmt.Errorf("%w: %s", ErrConflict, message)
	}
	switch action {
	case "replan":
		instruction := strings.TrimSpace(in.Instruction)
		if instruction == "" || len([]rune(instruction)) > 8000 {
			s.submitMu.Unlock()
			return item, *r, fmt.Errorf("%w: 重新规划需要 1–8000 字指导", ErrInvalid)
		}
		target := 0
		if in.TargetStepIndex != nil {
			target = *in.TargetStepIndex
		}
		if target < 0 || target >= len(item.Steps) {
			return fail("纠偏目标步骤不存在")
		}
		if in.Worktree != nil {
			s.submitMu.Unlock()
			return s.replanInWorktree(ctx, item, *r, in, record)
		}
		if in.Recovery != nil {
			s.submitMu.Unlock()
			return s.replanHeldStage(ctx, item, *r, in, instruction, record)
		}
		if err := s.validateStageReplan(ctx, &item, r, target); err != nil {
			s.submitMu.Unlock()
			return item, *r, err
		}
		old := *r
		s.submitMu.Unlock()
		if err = s.stageRuntime.VerifyStageStopped(ctx, item, old); err != nil {
			return item, old, err
		}
		sha, parent, be := old.continuationBoundary()
		if be != nil {
			return item, old, be
		}
		if sha != "" {
			if err = s.verifyStageBoundary(ctx, item, sha, parent); err != nil {
				return item, old, err
			}
		}
		if in.Workflow != nil {
			if err = validateWorkflow(in.Workflow, item.WorkspaceKind); err != nil {
				return item, old, err
			}
		}

		s.submitMu.Lock()
		item, err = s.store.GetRequirement(ctx, id)
		if err != nil {
			s.submitMu.Unlock()
			return item, old, err
		}
		r = item.activeRun()
		if r == nil || r.ID != old.ID || r.Revision != old.Revision || r.Revision != item.ExecutionRevision || r.Status != old.Status || item.Status == StatusDone || item.Status == StatusArchived ||
			r.BoundarySHA != old.BoundarySHA || r.BoundaryParent != old.BoundaryParent {
			s.submitMu.Unlock()
			return item, old, fmt.Errorf("%w: 阶段已变化", ErrConflict)
		}
		if err := s.validateStageReplan(ctx, &item, r, target); err != nil {
			s.submitMu.Unlock()
			return item, *r, err
		}
		record(r, r.ID)
		err = s.saveReplan(ctx, &item, r, in, instruction, target)
		s.submitMu.Unlock()
		return item, old, err
	case "resume", "retry-review":
		if err = s.validateStageRestart(ctx, item, r, action, in); err != nil {
			s.submitMu.Unlock()
			return item, *r, err
		}
		old := *r
		previousUpdate := item.UpdatedAt
		s.submitMu.Unlock()
		sources, err := s.inspectDependencySources(ctx, item)
		if err != nil {
			return item, old, err
		}
		if in.autoLoopID != "" {
			if err = s.verifyDeferredLoop(ctx, item, r, in.autoLoopID); err != nil {
				return item, old, err
			}
		}
		if action == "retry-review" {
			verifier, ok := s.stageRuntime.(interface {
				VerifyReviewRetry(context.Context, Requirement, StageRun) error
			})
			if !ok {
				return item, old, fmt.Errorf("%w: 执行器无法核实原审核轮次", ErrConflict)
			}
			err = verifier.VerifyReviewRetry(ctx, item, old)
			if err == nil {
				err = s.checkReviewHistory(ctx, item)
			}
		} else {
			err = s.stageRuntime.VerifyStageStopped(ctx, item, old)
		}
		if err != nil {
			return item, old, err
		}
		sha, parent, be := old.continuationBoundary()
		if be != nil {
			return item, old, be
		}
		if sha != "" && old.Stage != "review" {
			if err = s.verifyStageBoundary(ctx, item, sha, parent); err != nil {
				return item, old, err
			}
		}
		s.submitMu.Lock()
		item, err = s.store.GetRequirement(ctx, id)
		if err != nil {
			s.submitMu.Unlock()
			return item, old, err
		}
		r = item.activeRun()
		if r == nil || r.ID != old.ID || r.Revision != in.ExpectedRevision || r.Revision != item.ExecutionRevision || item.Status == StatusDone || item.Status == StatusArchived || (action == "retry-review" && item.UpdatedAt != previousUpdate) {
			s.submitMu.Unlock()
			return item, old, fmt.Errorf("%w: 阶段已变化", ErrConflict)
		}
		if err = s.validateStageRestart(ctx, item, r, action, in); err != nil {
			s.submitMu.Unlock()
			return item, old, err
		}
		if err = s.checkStageAccount(ctx, r.Requested); err != nil {
			s.submitMu.Unlock()
			return item, old, err
		}
		settings, e := s.store.GetSchedulerSettings(ctx)
		if e == nil && in.autoLoopID != "" && (!settings.Enabled || !item.canResumeLoop(r) || r.DeferredLoopID != in.autoLoopID || item.UpdatedAt != previousUpdate) {
			return fail("自动续跑条件已变化")
		}
		if e == nil {
			e = s.ensureExecutionCapacity(ctx, item, settings)
		}
		if e == nil {
			e = sources.verify(ctx, s, item)
		}
		if e != nil {
			s.submitMu.Unlock()
			return item, *r, e
		}
		// Preserve the exact instruction covered by the receipt digest. Trim
		// only in the prompt; the auditor cannot infer stripped whitespace.
		next := StageRun{ID: s.newID("stage"), Stage: r.Stage, Revision: r.Revision, Requested: r.Requested, CandidateSHA: r.CandidateSHA, ParentRunID: r.ID, Attempt: r.Attempt + 1, Generation: r.Generation + 1, Instruction: in.Instruction, Status: "queued", CreatedAt: s.Now()}
		note := "为同一固定候选创建新的独立审核"
		if action == "resume" {
			next.SessionID, next.Cursor = r.SessionID, r.Cursor
			note = "准备在原会话继续"
		}
		next.InputBoundarySHA, next.InputBoundaryParent = sha, parent
		if old.Stage == "review" {
			next.ReviewHistory = action == "retry-review" || old.ReviewHistory
			next.BoundarySHA, next.BoundaryParent = sha, parent
		}
		prompt, e := s.stagePrompt(ctx, item, next)
		if e != nil {
			s.submitMu.Unlock()
			return item, *r, e
		}
		if in.autoLoopID != "" {
			note = "已重新核对固定账号、原会话与工作区，继续已确认的循环"
		}
		record(r, next.ID)
		r.DeferredLoopID = ""
		item.StageRuns = append(item.StageRuns, next)
		item.Status = StatusQueued
		e = s.saveStage(ctx, &item, &item.StageRuns[len(item.StageRuns)-1], action, note)
		s.submitMu.Unlock()
		if e != nil {
			return item, next, e
		}
		updated, e := s.launchStage(ctx, item, next, prompt)
		if result := updated.activeRun(); result != nil {
			return updated, *result, e
		}
		return updated, next, e
	case "pause", "cancel":
		if action == "pause" && item.pendingLoop(r) {
			record(r, r.ID)
			r.DeferredLoopID = ""
			item.CurrentAction = "已人工暂停自动续跑"
			err = s.saveStage(ctx, &item, r, "paused", item.CurrentAction)
			s.submitMu.Unlock()
			return item, *r, err
		}
		if (action == "pause" && r.Status == "paused") || (action == "cancel" && r.Status == "cancelled") {
			s.submitMu.Unlock()
			return item, *r, nil
		}
		if action == "cancel" && r.Status == "paused" {
			record(r, r.ID)
			r.Status, r.DeferredLoopID = "cancelled", ""
			item.Status = StatusBlocked
			err = s.saveStage(ctx, &item, r, "cancelled", "已取消已确认停止的阶段")
			s.submitMu.Unlock()
			return item, *r, err
		}
		if r.Status != "running" && r.Status != "queued" {
			return fail("当前阶段没有可中断的活动轮次")
		}
		if r.ControlIntent != "" && r.ControlIntent != action {
			return fail("已有停止请求待原生确认")
		}
		if r.ControlIntent == "" {
			record(r, r.ID)
			r.ControlIntent = action
			err = s.saveStage(ctx, &item, r, "control.requested", "等待原生确认中断")
		}
		claim := *r
		s.submitMu.Unlock()
		if err != nil {
			return item, claim, err
		}
		obs, e := s.stageRuntime.StopStage(ctx, item, claim)
		if e != nil {
			return item, claim, e
		}
		// Only replay after native quiescence. A hold is not a stop receipt,
		// even if the original control request has already been recorded.
		for {
			if obs.State != StageOutcomeUnknown {
				obs, e = s.stageRuntime.ObserveStage(ctx, item, claim)
				if e != nil {
					return item, claim, e
				}
			}
			if claim.Stage == "do" && (obs.State == "interrupted" || obs.State == "failed" || obs.State == "completed") {
				obs.BoundarySHA, obs.BoundaryParent, e = s.stageBoundary(ctx, item)
				if e != nil {
					return item, claim, e
				}
			}
			updated, applyErr := s.applyStage(ctx, id, claim, obs)
			if applyErr != nil {
				return updated, claim, applyErr
			}
			result := updated.activeRun()
			if result == nil {
				return updated, claim, ErrConflict
			}
			if result.Status == StageOutcomeUnknown {
				return updated, *result, fmt.Errorf("%w: 阶段结果待核对，未确认停止", ErrConflict)
			}
			if result.ControlIntent == "" {
				return updated, *result, nil
			}
			if obs.Cursor <= claim.Cursor {
				return updated, *result, fmt.Errorf("%w: 等待核对本轮原生事件", ErrConflict)
			}
			item, claim = updated, *result
		}
	default:
		return fail("未知阶段操作")
	}
}

// Called under submitMu. Preserve the previous revision for audit and handoff.
func (s *Service) saveReplan(ctx context.Context, item *Requirement, r *StageRun, in StageControlInput, instruction string, target int) error {
	r.DeferredLoopID = ""
	item.Interventions = append(item.Interventions, Intervention{Worktree: in.Worktree, ID: s.newID("guidance"), RequestID: in.RequestID, Type: "rework", Message: instruction, TargetStepIndex: target, Status: "pending", PreviousSteps: append([]Step(nil), item.Steps...), CreatedAt: s.Now(), FromRevision: item.ExecutionRevision, ToRevision: item.ExecutionRevision + 1, Author: "user"})
	if in.Workflow != nil {
		item.Workflow = in.Workflow
	}
	item.ExecutionRevision++
	item.Status, item.SessionID, item.TurnID = StatusReady, "", ""
	item.AssignedProvider, item.AssignedModel, item.AssignedHarness, item.AssignedEffort, item.AssignedServiceTier, item.AssignedAccountRef, item.AssignedExecution = "", "", "", "", "", "", ""
	item.AssignedAt, item.StartedAt, item.CompletedAt, item.LoopCount = 0, 0, 0, 0
	item.CurrentStepIndex, item.Progress = target, target*90/len(item.Steps)
	item.ReviewSnapshot, item.Publication = nil, nil
	item.ReviewSummary, item.ReviewedCommitSHA, item.ReviewedCommitMode = "", "", ""
	item.ReviewedAt, item.ReviewedRevision = 0, 0
	item.CommitMessage, item.CommitError, item.LastError = "", "", ""
	for i, step := range item.Steps {
		if i < target {
			continue
		}
		item.Steps[i] = Step{ID: step.ID, Index: i, Text: step.Text, Status: "pending", InputSummary: step.InputSummary}
	}
	note := "已保存用户指导，下一修订已排队重新规划"
	if r.Recovery != nil {
		note = "已核对迟到的失败回执与现场，原轮次仍为失败；从新修订重新规划"
		if r.Recovery.DiscardedPlan != nil {
			note = "已核对只读规划失败和外部影响，保留失败记录，不采用原计划；从原输入重新规划"
		} else if r.Recovery.Projection != nil || r.Recovery.Interactive != nil || r.Recovery.MixedExit != nil {
			note = "已核对原生完成回执和现场，保留管理端写入失败记录；仅重新规划，未验收"
		}
	}
	if move := in.Worktree; move != nil {
		item.WorkspacePath, item.RequirePublishedDeps = move.TargetPath, true
		note = fmt.Sprintf("同仓库独立工作树重新规划，基线 %s，原工作区及会话保留", move.ExpectedBaseSHA)
		event := s.stageEvent(item, r, "replan", note)
		if err := s.store.SaveRequirementEdit(ctx, *item, move.ExpectedUpdatedAt, event); err != nil {
			return ErrStageRecoverySave
		}
		s.Notify()
		return nil
	}
	return s.saveStage(ctx, item, r, "replan", note)
}

func (s *Service) validateStageReplan(ctx context.Context, item *Requirement, run *StageRun, target int) error {
	if item.Workflow == nil || run.Unconfirmed != nil || run.ControlIntent != "" || target < 0 || target >= len(item.Steps) {
		return fmt.Errorf("%w: 当前阶段或纠偏目标不允许重新规划", ErrConflict)
	}
	switch run.Status {
	case "paused", "cancelled", "blocked", "failed":
	case "completed":
		// Older runtimes could finish without an identity. Never change the
		// terminal receipt or allow an unrelated handoff failure to bypass it.
		if run.Stage != "review" {
			eligible := run.Stage == "plan" && item.Status == StatusReady || run.Stage == "do" && item.Status == StatusBlocked
			if !eligible || !errors.Is(s.verifyStageEvidence(ctx, item, true), ErrConflict) {
				return fmt.Errorf("%w: 当前阶段不能重新规划", ErrConflict)
			}
		}
	default:
		return fmt.Errorf("%w: 请先暂停执行或等待审核结论", ErrConflict)
	}
	if run.Stage == "review" {
		if err := item.checkReviewSource(); err != nil {
			return err
		}
	}
	return s.verifyContributors(ctx, item, target)
}

// An interrupted or protocol-blocked stage keeps its native session and work
// context. Continuing that session is safer and cheaper than restarting a new
// revision from Plan. Other blocked states keep their explicit recovery gates.
func resumableBlockedStage(run *StageRun) bool {
	if run == nil || run.Stage == "review" || run.Status != "blocked" || run.ControlIntent != "" || run.SessionID == "" {
		return false
	}
	switch strings.TrimSpace(run.BlockedReason) {
	case "原生阶段中断或无法继续", "原生最终输出缺少有效结构化方案、结论或匹配的固定 SHA":
		return true
	}
	return false
}

func (s *Service) validateStageRestart(ctx context.Context, item Requirement, run *StageRun, action string, in StageControlInput) error {
	if run.Stage == "review" {
		if err := item.checkReviewSource(); err != nil {
			return err
		}
	}
	if action == "resume" {
		// Resume has no slot for a workflow, a target step or a snapshot.
		// Do not hash fields we would silently discard from new dispatches.
		if in.RequestID != strings.TrimSpace(in.RequestID) || in.Workflow != nil || in.TargetStepIndex != nil || in.ExpectedSnapshotSHA != "" {
			return ErrInvalid
		}
		if len([]rune(in.Instruction)) > 8000 {
			return fmt.Errorf("%w: 补充指导过长", ErrConflict)
		}
		if run.ControlIntent != "" || run.SessionID == "" ||
			(run.Status != "paused" && !resumableBlockedStage(run)) {
			return fmt.Errorf("%w: 仅可继续已确认暂停或可续接中断的原生会话", ErrConflict)
		}
		return s.verifyStageEvidence(ctx, &item, false)
	}

	if strings.TrimSpace(in.RequestID) == "" || in.ExpectedSnapshotSHA == "" || in.Instruction != "" || in.Workflow != nil || in.TargetStepIndex != nil {
		return fmt.Errorf("%w: 重试审核需提供请求标识和原候选 SHA，且不得变更指导、配置或步骤", ErrInvalid)
	}
	if item.Workflow == nil || item.Status != StatusBlocked || run.Stage != "review" || (run.Status != "failed" && run.Status != "blocked") || run.ControlIntent != "" || run.Verdict != "" {
		return fmt.Errorf("%w: 仅可重试已受阻或失败的独立审核", ErrConflict)
	}
	snapshot := item.ReviewSnapshot
	if snapshot == nil || snapshot.Revision != in.ExpectedRevision || snapshot.CommitSHA != in.ExpectedSnapshotSHA || run.CandidateSHA != snapshot.CommitSHA || run.BoundarySHA != snapshot.CommitSHA || snapshot.TreeSHA == "" {
		return fmt.Errorf("%w: 固定审核候选或修订已变化", ErrConflict)
	}
	if run.Observed == nil || run.Observed.ServiceTier == "" {
		return fmt.Errorf("%w: 重试审核必须核实原生服务档位", ErrConflict)
	}
	if err := s.verifyStageEvidence(ctx, &item, false); err != nil {
		return err
	}
	return executionEvidence(item)
}

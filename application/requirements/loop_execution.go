package requirements

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
)

func loopCompletionID(item Requirement) string {
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%d", item.ID, item.SessionID, item.TurnID, item.ExecutionRevision)
	return fmt.Sprintf("loop_done_%x", sha256.Sum256([]byte(key)))
}

func (service *Service) hasLoopEvent(ctx context.Context, id, eventID, kind string) (bool, error) {
	if store, ok := service.store.(interface {
		HasRequirementEvent(context.Context, string, string, string) (bool, error)
	}); ok {
		return store.HasRequirementEvent(ctx, id, eventID, kind)
	}
	events, err := service.store.ListEvents(ctx, id, 500)
	for _, event := range events {
		if event.ID == eventID && event.Kind == kind {
			return true, nil
		}
	}
	return false, err
}

// NeedsLoopSettlement includes cards left completed by older runtimes. Their
// eligibility is reconstructed only from the bound turn's durable native evidence.
func (service *Service) NeedsLoopSettlement(ctx context.Context, item Requirement) (bool, error) {
	if item.Mode != ModeLoop || (item.Status != StatusCompleted && item.Status != StatusReview) {
		return false, nil
	}
	found, err := service.hasLoopEvent(ctx, item.ID, loopCompletionID(item), "loop.completed")
	return !found, err
}

func (service *Service) loopReviewEvidence(ctx context.Context, item Requirement) error {
	if item.Mode != ModeLoop {
		return nil
	}
	ok, err := service.hasLoopEvent(ctx, item.ID, loopCompletionID(item), "loop.completed")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: 缺少本会话、本轮及当前修订的循环完成凭证，请等待原生终态核对或纠偏", ErrConflict)
	}
	return nil
}

// SettleLoopTurn is called synchronously after the native turn completes and its
// final step reports are recorded. State and the decision share one transaction.
// A positive revision authorizes a separate continuation after unsubscribing.
func (service *Service) SettleLoopTurn(ctx context.Context, id, sessionID, turnID, final string, hadWork, recovery bool) (handled bool, resumeRevision int) {
	handled, resumeRevision, _ = service.settleLoopTurn(ctx, id, sessionID, turnID, final, hadWork, recovery)
	return handled, resumeRevision
}

func (service *Service) settleLoopTurn(ctx context.Context, id, sessionID, turnID, final string, hadWork, recovery bool) (bool, int, error) {
	service.submitMu.Lock()
	defer service.submitMu.Unlock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil {
		return true, 0, err
	}
	if item.Mode != ModeLoop {
		return false, 0, nil
	}
	if item.OutcomePending() || item.SessionID != sessionID || item.TurnID != turnID || sessionID == "" || turnID == "" {
		return true, 0, nil
	}
	legacy := recovery && (item.Status == StatusCompleted || item.Status == StatusReview)
	if legacy {
		missing, err := service.NeedsLoopSettlement(ctx, item)
		if err != nil || !missing {
			return true, 0, err
		}
	} else if !item.IsActive() || item.Status == StatusPaused {
		return true, 0, nil
	}
	if item.Workflow != nil {
		r := item.activeRun()
		if r == nil || r.Stage != "do" || r.ControlIntent != "" || r.Status != "running" && !(legacy && r.Status == "completed") {
			return true, 0, nil
		}
		if err := r.verifyDoExit(); err != nil {
			return true, 0, err
		}
		if err := service.verifyStageEvidence(ctx, &item, r.Status == "completed"); err != nil {
			return true, 0, err
		}
	}

	final = strings.TrimSpace(final)
	digest := sha256.Sum256([]byte(id + "\x00" + sessionID + "\x00" + final))
	continuationID := fmt.Sprintf("loop_%x", digest)
	repeated, err := service.hasLoopEvent(ctx, id, continuationID, "loop.continue")
	if err != nil {
		return true, 0, err
	}
	pending := -1
	for i, step := range item.Steps {
		if step.Status != "done" {
			pending = i
			break
		}
	}
	done, cont := 0, 0
	for _, line := range strings.Split(final, "\n") {
		switch strings.TrimSpace(line) {
		case LoopDoneMarker:
			done++
		case LoopContinueMarker:
			cont++
		}
	}

	kind, note := "loop.waiting", "没有唯一的循环决策标记，请核对本轮产物后继续"
	shouldContinue := false
	switch {
	case !hadWork:
		note = "本轮没有可确认的已结束工具活动，请人工核对"
	case repeated:
		note = "本轮重复了已有回复，自动续跑已停止"
	case done == 1 && cont == 0 && executionEvidence(item) == nil:
		kind, note = "loop.completed", "循环执行完成，等待独立 Review"
	case item.LoopCount+1 >= LoopSafetyLimit:
		note = fmt.Sprintf("已达到 %d 轮上限，请人工确认", LoopSafetyLimit)
	case cont == 1 && done == 0 && pending >= 0 && recovery:
		note = "已核对原生继续标记，等待手动继续原会话"
	case cont == 1 && done == 0 && pending >= 0:
		kind, note = "loop.continue", fmt.Sprintf("继续第 %d 轮，从步骤 %d 接着执行", item.LoopCount+2, pending+1)
		shouldContinue = true
	case done == 1 && cont == 0:
		note = "收到结束标记，但步骤产出尚未齐全，请人工确认"
	case cont == 1 && done == 0:
		note = "收到继续标记，但没有待执行步骤，请确认新的目标"
	}

	now := service.Now()
	eventID := service.newID("evt")
	item.ProgressNote, item.UpdatedAt, item.LastError = note, now, ""
	if kind == "loop.completed" {
		eventID = loopCompletionID(item)
		if item.CompletedAt == 0 {
			item.CompletedAt = now
		}
		if item.Status != StatusReview {
			item.Status, item.Progress = StatusCompleted, 92
			item.CurrentAction, item.NextAction = "等待独立 Review", "检查实际改动与验证结果"
		}
	} else {
		item.Status, item.Progress, item.CompletedAt = StatusPaused, executionProgress(item.Steps), 0
		item.CurrentAction, item.NextAction = "等待确认是否继续", ""
		item.ReviewSummary, item.ReviewedRevision, item.ReviewedAt = "", 0, 0
		item.ReviewedCommitSHA, item.ReviewedCommitMode = "", ""
		item.ReviewSnapshot = nil
		item.Publication = nil
		if pending >= 0 {
			item.CurrentStepIndex, item.NextAction = pending, item.Steps[pending].Text
		}
		if shouldContinue {
			eventID = continuationID
			if item.Workflow == nil && item.RequirePublishedDeps {
				// Keep the current revision while the subscription closes and the
				// Git gate is checked. A failed check can be retried manually.
				item.PendingSourceLoop = loopCompletionID(item)
			} else {
				item.LoopCount++
				if item.Workflow == nil {
					item.ExecutionRevision++
				}
			}
			item.CurrentAction = "正在准备原会话的下一轮"
		}
	}
	stageID := ""
	if item.Workflow != nil {
		run := item.activeRun()
		stageID = run.ID
		switch {
		case shouldContinue:
			// A sibling can enter an outcome hold during the previous turn.
			// Recheck under submitMu, just like an explicit resume, before
			// persisting the next claim (even for two parallel cards).
			settings, issue := service.store.GetSchedulerSettings(ctx)
			if issue == nil {
				issue = service.ensureExecutionCapacity(ctx, item, settings)
			}
			if issue == nil {
				issue = service.checkStageAccount(ctx, run.Requested)
			}
			if issue != nil || item.RequirePublishedDeps {
				// Keep the original decision and repetition fence. No new command,
				// session or stage attempt exists until the guarded resume succeeds.
				// Source inspection requires Git outside this settlement transaction.
				note = "已确认续跑，等待调度器重新核对前置源码分支"
				if issue != nil {
					note = "已确认续跑，等待执行条件恢复：" + issue.Error()
				}
				run.Status, run.DeferredLoopID, run.UpdatedAt = "paused", continuationID, now
				item.ActiveStageStatus, item.ProgressNote = run.Status, note
				item.CurrentAction = "等待调度器核对自动续跑条件"
				shouldContinue = false
				break
			}
			run.Status, run.OutputSummary, run.UpdatedAt = "completed", note, now
			next := StageRun{ID: service.newID("stage"), ParentRunID: run.ID, Stage: "do", Revision: item.ExecutionRevision, Attempt: run.Attempt + 1, Generation: run.Generation + 1, Requested: run.Requested, Status: "queued", SessionID: sessionID, InputBoundarySHA: run.BoundarySHA, InputBoundaryParent: run.BoundaryParent, Cursor: run.Cursor, CreatedAt: now, UpdatedAt: now}
			item.StageRuns = append(item.StageRuns, next)
			item.ActiveStageRunID, item.ActiveStage, item.ActiveStageStatus = next.ID, next.Stage, next.Status
			item.TurnID, item.Status = "", StatusQueued
		case kind != "loop.completed":
			run.Status, run.BlockedReason, run.UpdatedAt = "paused", note, now
			item.ActiveStageStatus = "paused"
		}
	}
	event := Event{StageRunID: stageID, TurnID: turnID, ID: eventID, RequirementID: id, Kind: kind, Message: note, Actor: "runtime",
		StepIndex: item.CurrentStepIndex, Progress: item.Progress, Revision: item.ExecutionRevision, At: now}
	if kind == "loop.waiting" {
		if summary := stepBlockage(item.Steps); summary != "" {
			event.Message += "\n" + summary
		}
	}
	if err := service.store.SaveRequirementWithEvent(ctx, item, event); err != nil {
		return true, 0, err
	}
	if stageID != "" {
		service.liveStageTurns.CompareAndDelete(stageID, turnID)
	}
	service.Notify()
	if shouldContinue {
		return true, item.ExecutionRevision, nil
	}
	return true, 0, nil
}

// ResumeSettledLoop runs only after the old subscription is gone. A concurrent
// user correction or manual continuation invalidates this specific permission.
func (service *Service) ResumeSettledLoop(ctx context.Context, dispatcher Dispatcher, id, sessionID, turnID string, revision int) {
	unlock := service.lockExecution(id)
	defer unlock()
	item, err := service.store.GetRequirement(ctx, id)
	if err != nil || item.Workflow != nil || item.Status != StatusPaused || item.ExecutionRevision != revision || item.SessionID != sessionID || item.TurnID != turnID {
		return
	}
	if item.RequirePublishedDeps && item.PendingSourceLoop != loopCompletionID(item) {
		return
	}
	if _, err := service.resumeExecution(ctx, dispatcher, id); err != nil {
		service.appendEvent(context.WithoutCancel(ctx), id, "loop.resume_failed", "自动续跑未启动："+err.Error())
		service.Notify()
	}
}

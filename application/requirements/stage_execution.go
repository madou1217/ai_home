package requirements

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

func (s *Service) startNextStage(ctx context.Context, item Requirement, path, kind string, scheduled bool) (Requirement, error) {
	if s.stageRuntime == nil {
		return Requirement{}, ErrUnavailable
	}
	if _, ok := s.store.(stageEventStore); !ok {
		return Requirement{}, fmt.Errorf("%w: 阶段存储不支持事件批次事务", ErrUnavailable)
	}
	if path != "" && path != item.WorkspacePath || kind != "" && kind != item.WorkspaceKind {
		return Requirement{}, fmt.Errorf("%w: 请先保存阶段工作区", ErrConflict)
	}
	previous := item.activeRun()
	stage := item.nextStage()
	if stage == "" {
		return Requirement{}, fmt.Errorf("%w: 当前阶段不能重新领取", ErrConflict)
	}
	sources, err := s.inspectDependencySources(ctx, item)
	if err != nil {
		return Requirement{}, err
	}
	var parentSHA, parentVersion string
	if previous != nil {
		var boundaryErr error
		parentSHA, parentVersion, boundaryErr = previous.continuationBoundary()
		if boundaryErr != nil {
			return Requirement{}, boundaryErr
		}
	}
	var baseline workspaceStartCheck
	claimNote := "已领取，准备建立本地原生会话"
	// A completed Plan may switch from Do back to Plan. Resolve only the
	// actual next account, outside submitMu and before the filesystem check.
	if stage == "review" || parentSHA == "" {
		if err := s.checkStageAccount(ctx, item.Workflow.spec(stage)); err != nil {
			return Requirement{}, err
		}
	}
	if stage != "review" {
		if previous != nil && parentSHA != "" {
			all, readErr := s.store.ListRequirements(ctx)
			if readErr != nil {
				return Requirement{}, readErr
			}
			// Busy workspaces are ordinary scheduler skips. Check them before
			// a Git scan or a native quiescence call, then recheck on claim.
			settings, e := s.store.GetSchedulerSettings(ctx)
			if e != nil {
				return Requirement{}, e
			}
			if e = s.checkExecutionCapacity(ctx, item, settings, all); e != nil {
				return Requirement{}, e
			}
			latest := latestReviewedWorkspaceVersion(all, item.WorkspacePath)
			baseline = workspaceStartCheck{item: item, path: item.WorkspacePath, checkBaseline: true}
			if latest != nil {
				baseline.baselineID, baseline.baselineSHA = latest.ID, latest.CommitSHA
			}
			if stage == "do" && latest != nil && latest.CommitSHA != parentVersion {
				parentSHA, err = s.planBoundaryAfterSibling(ctx, item, *previous, *latest)
				if err == nil {
					stage, parentVersion = "plan", latest.CommitSHA
					claimNote = fmt.Sprintf("同工作区需求 %s 已验收，基于 %s 重新规划", latest.ID, parentVersion)
				}
			} else if baseline.baselineSHA != parentVersion {
				err = fmt.Errorf("%w: 工作区验收基线已变化，请核对后交接", ErrConflict)
			} else if err = s.checkStageAccount(ctx, item.Workflow.spec(stage)); err == nil {
				err = s.verifyStageWorkspace(ctx, item, parentSHA)
			}
		} else {
			baseline, err = s.verifyWorkspaceBeforeStart(ctx, item, item.WorkspacePath, item.WorkspaceKind, false)
		}
		if err != nil {
			return Requirement{}, err
		}
	}
	boundarySHA, boundaryParent := parentSHA, parentVersion
	if stage == "plan" {
		if previous != nil && parentSHA != "" {
			boundarySHA, boundaryParent = parentSHA, parentVersion
		} else {
			boundarySHA, boundaryParent, err = s.stageBoundary(ctx, item)
			if err != nil {
				return Requirement{}, err
			}
		}
	}
	s.submitMu.Lock()
	current, err := s.store.GetRequirement(ctx, item.ID)
	if err == nil && !sameDispatchSnapshot(current, item) {
		err = fmt.Errorf("%w: 阶段领取前需求已变化", ErrConflict)
	}
	if err == nil && stage != "review" {
		err = s.checkWorkspaceBaselineStillCurrent(ctx, baseline)
	}
	if err == nil && stage != "plan" {
		err = s.verifyStageEvidence(ctx, &current, true)
	}
	if err == nil && stage == "review" {
		err = current.checkReviewSource()
		if err == nil && (current.ReviewSnapshot.CommitSHA != parentSHA || current.activeRun().BoundaryParent != parentVersion) {
			err = fmt.Errorf("%w: 领取审核时 Do 出口或基线已变化", ErrConflict)
		}
	}
	if err == nil {
		err = validateWorkflow(current.Workflow, current.WorkspaceKind)
	}
	if err == nil {
		err = s.checkStageAccount(ctx, current.Workflow.spec(stage))
	}
	if err == nil && (current.WorkspacePath == "" || len(current.Steps) == 0) {
		err = fmt.Errorf("%w: 先绑定本地工作区及验收步骤", ErrInvalid)
	}
	if err == nil {
		var settings SchedulerSettings
		settings, err = s.store.GetSchedulerSettings(ctx)
		if err == nil && scheduled && !settings.Enabled {
			err = fmt.Errorf("%w: 自动调度已关闭", ErrConflict)
		}
		if err == nil {
			err = s.ensureExecutionCapacity(ctx, current, settings)
		}
		if err == nil {
			err = sources.verify(ctx, s, current)
		}
	}
	if err != nil {
		s.submitMu.Unlock()
		return Requirement{}, err
	}
	if current.ExecutionRevision < 1 {
		current.ExecutionRevision = 1
	}
	now := s.Now()
	run := StageRun{ID: s.newID("stage"), Revision: current.ExecutionRevision, Stage: stage, Attempt: 1, Generation: 1, InputBoundarySHA: boundarySHA, InputBoundaryParent: boundaryParent, Status: "queued", CreatedAt: now, Requested: current.Workflow.spec(stage)}
	if previous != nil {
		run.ParentRunID = previous.ID
	}
	for _, old := range current.StageRuns {
		if old.Stage == stage && old.Revision == run.Revision {
			run.Attempt++
		}
	}
	if stage == "review" {
		run.CandidateSHA = current.ReviewSnapshot.CommitSHA
		run.BoundarySHA = run.CandidateSHA
		run.BoundaryParent = parentVersion
	}
	prompt, err := s.stagePrompt(ctx, current, run)
	if err != nil {
		s.submitMu.Unlock()
		return Requirement{}, err
	}
	current.StageRuns = append(current.StageRuns, run)
	current.Status = StatusQueued
	current.LastError = ""
	err = s.saveStage(ctx, &current, &current.StageRuns[len(current.StageRuns)-1], "claimed", claimNote)
	s.submitMu.Unlock()
	if err != nil {
		return Requirement{}, err
	}
	return s.launchStage(ctx, current, run, prompt)
}
func (s *Service) launchStage(ctx context.Context, item Requirement, run StageRun, prompt string) (Requirement, error) {
	obs, err := s.stageRuntime.StartStage(ctx, item, run, prompt)
	if err != nil {
		obs.State = "blocked"
		obs.Reason = err.Error()
	} else if obs.Submitted && run.Stage == "do" && item.Mode == ModeLoop && obs.TurnID != "" {
		s.liveStageTurns.Store(run.ID, obs.TurnID)
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	current, saveErr := s.applyStage(persist, item.ID, run, obs)
	if saveErr != nil {
		return current, saveErr
	}
	return current, err
}
func (s *Service) stagePrompt(ctx context.Context, item Requirement, run StageRun) (string, error) {
	// A first resume constructs its prompt before the new run is saved. Recovery
	// may already have it. Build a local view without mutating either history.
	if run.Instruction != "" && !slices.ContainsFunc(item.StageRuns, func(stored StageRun) bool { return stored.ID == run.ID }) {
		item.StageRuns = append(slices.Clone(item.StageRuns), run)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "需求 %s，修订 %d，阶段 %s。\n%s\n%s\n", item.ID, item.ExecutionRevision, run.Stage, item.Title, item.Description)
	for _, step := range item.Steps {
		fmt.Fprintf(&b, "步骤 %s：%s\n", step.ID, step.Text)
	}
	// Do already includes the same ledger in buildExecutionPrompt.
	if run.Stage != "do" {
		writeRevisionGuidance(&b, item)
	}
	if run.Stage == "plan" || run.Stage == "do" {
		writeStageHandoff(&b, run)
	}
	switch run.Stage {
	case "plan":
		for _, id := range item.DependsOn {
			p, e := s.store.GetRequirement(ctx, id)
			if e != nil {
				return "", e
			}
			b.WriteString(dependencyHandoff(p))
		}
		b.WriteString("只读规划。为既定步骤制定具体实施顺序、验证方法和风险。最终只输出 JSON 对象 {\"summary\":\"具体执行方案及验证\"}。")
	case "do":
		text, e := s.buildExecutionPrompt(ctx, item)
		if e != nil {
			return "", e
		}
		b.WriteString(text)
		// A first Do has a direct Plan parent, including a refreshed Plan.
		// Resumed and looped Do runs retain the latest completed Plan in
		// their revision; their direct parent is another Do.
		parent := slices.IndexFunc(item.StageRuns, func(r StageRun) bool { return r.ID == run.ParentRunID })
		if parent >= 0 && item.StageRuns[parent].Stage == "plan" {
			r := item.StageRuns[parent]
			if r.Status != "completed" || r.Revision != run.Revision {
				return "", fmt.Errorf("%w: 本次执行的父规划尚未完成或修订已变化", ErrConflict)
			}
			b.WriteString("\n已接受的执行方案：\n" + r.OutputSummary)
			break
		}
		for i := len(item.StageRuns) - 1; i >= 0; i-- {
			r := item.StageRuns[i]
			if r.Stage == "plan" && r.Status == "completed" && r.Revision == run.Revision {
				b.WriteString("\n已接受的执行方案：\n" + r.OutputSummary)
				break
			}
		}
	case "review":
		if item.RequirePublishedDeps {
			for _, id := range item.DependsOn {
				dependency, err := s.store.GetRequirement(ctx, id)
				if err != nil {
					return "", err
				}
				b.WriteString(sourceHandoff(dependency))
			}
		}
		c := item.ReviewSnapshot
		fmt.Fprintf(&b, "独立只读审核。候选 %s，比较基线 %s。用 git show / git diff 检查固定提交和验证证据，以实际代码变更判定是否满足每项验收。最终只输出 JSON 对象 {\"candidateSha\":\"%s\",\"verdict\":\"approve 或 changes_requested\",\"summary\":\"逐项证据、问题和风险\"}。\n", c.CommitSHA, c.BaseSHA, c.CommitSHA)
		for _, st := range item.Steps {
			fmt.Fprintf(&b, "实施证据 %s：%s\n", st.ID, st.OutputSummary)
		}
	}
	return b.String(), nil
}

// ReconcileStage reads only the persisted claim. Unknown submit results never create a new turn.
func (s *Service) ReconcileStage(ctx context.Context, id string, allowNext bool) error {
	if s.stageRuntime == nil || s.ExecutionInFlight(id) {
		return nil
	}
	item, err := s.store.GetRequirement(ctx, id)
	if err != nil || item.Workflow == nil {
		return err
	}
	r := item.activeRun()
	if r == nil || r.Status == StageOutcomeUnknown {
		return nil
	}
	if allowNext && item.pendingLoop(r) {
		return s.resumeDeferredLoop(ctx, item, *r)
	}
	if r.Status == "completed" && allowNext && item.Status == StatusReview {
		if r.Stage == "do" && item.ReviewSnapshot == nil {
			_, err = s.PrepareReviewSnapshot(ctx, id, item.ExecutionRevision, "")
			return s.blockReviewHandoff(ctx, item, err)
		}
		if err := item.checkReviewSource(); err != nil {
			return s.blockReviewHandoff(ctx, item, err)
		}
		if r.Stage == "do" {
			if err := s.verifyStageEvidence(ctx, &item, true); err != nil {
				return s.blockReviewHandoff(ctx, item, err)
			}
			unlock := s.lockExecution(id)
			defer unlock()
			_, err = s.startNextStage(ctx, item, "", "", true)
			return err
		}
	}
	observing := r.Status == "running" || r.Status == "queued" || r.ControlIntent != ""
	if !observing {
		return nil
	}
	obs, err := s.stageRuntime.ObserveStage(ctx, item, *r)
	if err != nil {
		return err
	}
	if r.ControlIntent != "" && (obs.State == "" || obs.State == "halt" || obs.State == "draining") && obs.TurnID != "" {
		stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		stopped, stopErr := s.stageRuntime.StopStage(stopCtx, item, *r)
		cancel()
		if stopErr == nil && stopped.State != "" {
			obs, err = s.stageRuntime.ObserveStage(ctx, item, *r)
			if err != nil {
				return err
			}
		}
	}
	if r.Stage == "do" && (r.BoundarySHA == "" || r.BoundaryTurnID != obs.TurnID) && (obs.State == "interrupted" || obs.State == "failed" || obs.State == "completed") {
		obs.BoundarySHA, obs.BoundaryParent, err = s.stageBoundary(ctx, item)
		if err != nil {
			return err
		}
	}
	_, err = s.applyStage(ctx, id, *r, obs)
	return err
}
func (s *Service) applyStage(ctx context.Context, id string, claim StageRun, obs StageObservation) (Requirement, error) {
	// Bind progress to exactly one generation. Legacy Do callbacks cannot mutate stage-owned cards.
	s.submitMu.Lock()
	item, e := s.store.GetRequirement(ctx, id)
	if e != nil {
		s.submitMu.Unlock()
		return Requirement{}, e
	}
	r := item.activeRun()
	if r == nil || r.ID != claim.ID || r.Generation != claim.Generation || r.Revision != claim.Revision || r.Revision != item.ExecutionRevision || r.Status == StageOutcomeUnknown || r.Status != "queued" && r.Status != "running" && r.ControlIntent == "" {
		s.submitMu.Unlock()
		return item, nil
	}
	if r.SessionID != "" && obs.SessionID != "" && r.SessionID != obs.SessionID || r.TurnID != "" && obs.TurnID != "" && r.TurnID != obs.TurnID {
		s.submitMu.Unlock()
		return item, fmt.Errorf("%w: 阶段会话或轮次不匹配", ErrConflict)
	}
	if obs.State == StageOutcomeUnknown {
		defer s.submitMu.Unlock()
		err := s.holdUnknownStage(ctx, &item, r, obs)
		return item, err
	}
	if obs.Cursor < r.Cursor && obs.Cursor != 0 {
		s.submitMu.Unlock()
		return item, nil
	}
	old := *r
	oldRequirementStatus := item.Status
	if obs.BoundarySHA != "" {
		r.BoundarySHA, r.BoundaryParent, r.BoundaryTurnID = obs.BoundarySHA, obs.BoundaryParent, obs.TurnID
	}
	if obs.LastActivityAt > 0 && obs.LastActivityAt >= r.LastActivityAt {
		r.CurrentAction = obs.CurrentAction
		r.NextAction = obs.NextAction
		r.LastActivityAt = obs.LastActivityAt
	}
	r.updateObserved(obs)
	if obs.SessionID != "" {
		r.SessionID = obs.SessionID
	}
	if obs.TurnID != "" {
		r.TurnID = obs.TurnID
	}
	if obs.NativeThreadID != "" {
		r.NativeThreadID = obs.NativeThreadID
	}
	if obs.Resolved != nil {
		r.Resolved = obs.Resolved
	}
	if obs.Subagents != nil {
		r.Subagents = obs.Subagents
		if len(r.Subagents) == 0 {
			r.Subagents = nil
		}
	}
	if obs.Cursor > r.Cursor {
		r.Cursor = obs.Cursor
	}
	if r.SessionID != "" && r.TurnID != "" && r.Status == "queued" {
		r.Status = "running"
		item.Status = StatusRunning
	}
	if r.Stage == "do" && r.SessionID != "" {
		item.SessionID, item.TurnID = r.SessionID, r.TurnID
		item.AssignedProvider, item.AssignedHarness, item.AssignedExecution = r.Requested.Provider, r.Requested.Provider, ExecutionNative
		item.AssignedAccountRef, item.AssignedModel, item.AssignedEffort, item.AssignedServiceTier = r.Requested.AccountRef, r.Requested.Model, r.Requested.ReasoningEffort, r.Requested.ServiceTier
		if item.AssignedAt == 0 {
			item.AssignedAt = s.Now()
		}
		if r.TurnID != "" && item.StartedAt == 0 {
			item.StartedAt = s.Now()
		}
	}
	// A crash between persisting cursor and step outputs must replay the same events.
	if len(obs.Updates) > 0 && r.Stage == "do" {
		writer, ok := s.store.(stageEventStore)
		if !ok {
			s.submitMu.Unlock()
			return item, ErrUnavailable
		}
		events := make([]Event, 0, len(obs.Updates)+1)
		for _, u := range obs.Updates {
			if u.StageEventSeq <= old.Cursor {
				continue
			}
			if u.StageEventSeq <= 0 || u.StageEventSeq > obs.Cursor || r.SessionID == "" || r.TurnID == "" {
				s.submitMu.Unlock()
				return item, fmt.Errorf("%w: 原生事件序号或轮次不匹配", ErrConflict)
			}
			u.StageRunID, u.SessionID, u.TurnID = r.ID, r.SessionID, r.TurnID
			if event := s.projectProgress(&item, u); event != nil {
				events = append(events, *event)
			}
		}
		if obs.Cursor > old.Cursor {
			// The cursor is part of the same transaction, not an audit event.
			// Keep genuine new model/state evidence, without duplicating actions
			// already represented by this page's real progress events.
			kind, note := stageObservationActivity(old, *r, len(events) == 0)
			if note != "" {
				events = append(events, s.stageEvent(&item, r, kind, note))
			} else {
				syncStageProjection(&item, r)
			}
			if e = writer.SaveRequirementWithEvents(ctx, item, events); e != nil {
				s.submitMu.Unlock()
				return item, e
			}
			s.Notify()
		}
		s.submitMu.Unlock()
		obs.Updates = nil
		return s.applyStage(ctx, id, claim, obs)
	}
	// Check after durable progress replay and boundary capture, before even a
	// loop decision. A transient read error is not a terminal worker failure.
	if obs.State == "completed" && r.ControlIntent == "" {
		var err error
		if r.Stage == "do" {
			err = r.verifyDoExit()
		}
		if err == nil {
			err = s.verifyStageEvidence(ctx, &item, false)
		}
		if err != nil {
			if !errors.Is(err, ErrConflict) {
				s.submitMu.Unlock()
				return item, err
			}
			obs.State, obs.Reason = "blocked", err.Error()
		}
	}
	if obs.State == "completed" && r.ControlIntent == "" && r.Stage == "do" && item.Mode == ModeLoop && item.Status != StatusCompleted && item.Status != StatusPaused {
		if e = s.saveStage(ctx, &item, r, "observed", "正在核对本轮执行证据"); e != nil {
			s.submitMu.Unlock()
			return item, e
		}
		s.submitMu.Unlock()
		// Only a committed decision consumes live continuation. Reconciliation
		// can retry storage errors without resubmitting the native command.
		live, _ := s.liveStageTurns.Load(r.ID)
		_, nextRevision, err := s.settleLoopTurn(ctx, id, r.SessionID, r.TurnID, obs.Final, obs.HadWork, live != r.TurnID)
		if err != nil {
			return item, err
		}
		current, err := s.store.GetRequirement(ctx, id)
		if err != nil {
			return current, err
		}
		if nextRevision != 0 {
			unlock := s.lockExecution(id)
			defer unlock()
			current, err = s.store.GetRequirement(ctx, id)
			if err != nil {
				return current, err
			}
			next := current.activeRun()
			if next == nil || next.ParentRunID != claim.ID || next.Revision != nextRevision || next.Status != "queued" || next.ControlIntent != "" {
				return current, nil
			}
			prompt, err := s.stagePrompt(ctx, current, *next)
			if err != nil {
				return current, err
			}
			return s.launchStage(ctx, current, *next, prompt)
		}
		if current.Status != StatusCompleted {
			return current, nil
		}
		return s.applyStage(ctx, id, claim, obs)
	}
	note := ""
	switch obs.State {
	case "halt":
		r.ControlIntent = "safety_stop"
		r.BlockedReason = obs.Reason
		item.Status = StatusWaiting
		note = obs.Reason
	case "draining":
		item.Status = StatusWaiting
		note = obs.CurrentAction
	case "interrupted", "failed", "blocked", "not_started", "completed":
		s.liveStageTurns.Delete(r.ID)
		if r.ControlIntent != "" {
			switch {
			case r.ControlIntent == "safety_stop" || stageModelMismatch(*r):
				r.Status = "blocked"
				item.Status = StatusBlocked
				note = r.BlockedReason
				if note == "" {
					note = "实际原生模型与本阶段指定的模型不一致"
				}
				r.BlockedReason = note
			case obs.State == "interrupted":
				if r.ControlIntent == "cancel" {
					r.Status = "cancelled"
					item.Status = StatusBlocked
				} else {
					r.Status = "paused"
					item.Status = StatusPaused
				}
				note = "已由原生终态确认中断"
			case obs.State == "completed" || obs.State == "failed":
				r.Status = "blocked"
				item.Status = StatusBlocked
				note = "停止请求与原生终态相遇，等待明确纠偏"
			case obs.State == "not_started":
				r.Status = "blocked"
				item.Status = StatusBlocked
				note = "原生没有接受该轮次，可明确重新规划"
			default:
				s.submitMu.Unlock()
				return item, nil
			}
			r.ControlIntent = ""
		} else if obs.State != "completed" {
			r.Status = "blocked"
			if obs.State == "failed" {
				r.Status = "failed"
			}
			item.Status = StatusBlocked
			note = obs.Reason
			if note == "" {
				note = "原生阶段中断或无法继续"
			}
			r.BlockedReason = note
		} else {
			note = obs.Summary
			switch r.Stage {
			case "plan":
				if obs.Summary == "" {
					note = "规划缺少结构化执行方案"
					r.Status = "blocked"
					item.Status = StatusBlocked
				} else {
					r.Status = "completed"
					item.Status = StatusReady
				}
			case "do":
				if e := executionEvidence(item); e != nil {
					note = e.Error()
					r.Status = "blocked"
					item.Status = StatusBlocked
				} else if strings.TrimSpace(obs.Summary) == "" {
					note, r.Status, item.Status = "缺少执行轮次的最终摘要", "blocked", StatusBlocked
				} else {
					r.Status = "completed"
					item.Status = StatusReview
					item.CompletedAt = s.Now()
					item.Progress = 95
				}
			case "review":
				if item.checkReviewSource() != nil || obs.Summary == "" || obs.Verdict != "approve" && obs.Verdict != "changes_requested" {
					note = "审核结论、候选 SHA 或修订不匹配"
					r.Status = "blocked"
					item.Status = StatusBlocked
				} else {
					r.Status = "completed"
					item.Status = StatusReview
					r.Verdict = obs.Verdict
				}
			}
			if r.Status == "blocked" {
				r.BlockedReason = note
			} else {
				r.OutputSummary = obs.Summary
			}
		}
	}
	// Plan/Review have no Do progress projection. A distinct canonical action
	// with the same safe summary is still real work, not an idle polling repeat.
	freshRepeatedAction := r.Stage != "do" && (obs.State == "" || obs.State == "running") &&
		obs.Cursor > old.Cursor && obs.LastActivityAt > old.LastActivityAt && strings.TrimSpace(r.CurrentAction) != "" &&
		r.CurrentAction == old.CurrentAction && r.NextAction == old.NextAction
	if !stageContentChanged(old, *r) && oldRequirementStatus == item.Status && !freshRepeatedAction {
		if !reflect.DeepEqual(old, *r) {
			e = s.store.SaveRequirement(ctx, item)
		}
		s.submitMu.Unlock()
		return item, e
	}
	kind := r.Status
	if note == "" {
		kind, note = stageObservationActivity(old, *r, true)
	} else if !reflect.DeepEqual(old.Observed, r.Observed) && r.Observed != nil {
		// A short Plan/Review may first expose identity together with its terminal
		// result. Keep it in that terminal event rather than a heartbeat.
		note += "\n" + stageObservedIdentityNote(r.Observed)
	}
	if freshRepeatedAction {
		if note != "" {
			note += "；"
		}
		note += r.CurrentAction
	}
	if note == "" {
		syncStageProjection(&item, r)
		e = s.store.SaveRequirement(ctx, item)
		if e == nil {
			s.Notify()
		}
	} else {
		e = s.saveStage(ctx, &item, r, kind, note)
	}
	s.submitMu.Unlock()
	return item, e
}

func stageModelMismatch(r StageRun) bool {
	return r.Observed != nil && r.Observed.Model != "" && r.Observed.Model != r.Requested.Model
}

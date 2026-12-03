package requirementruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

func (d *WorkDispatcher) ObserveStage(ctx context.Context, item requirements.Requirement, r requirements.StageRun) (requirements.StageObservation, error) {
	var o requirements.StageObservation
	c, e := d.stageChat()
	if e != nil {
		return o, e
	}
	sid := stageSessionID(r)
	s, e := c.Store().GetSession(ctx, sid)
	if e != nil {
		return o, e
	}
	if s == nil {
		if time.Now().UnixMilli()-r.UpdatedAt > 60000 {
			o.State = "not_started"
			o.Reason = "未发现持久会话，未重新派发未知请求"
		}
		return o, nil
	}
	b, _ := s.RuntimeBinding["requirementStage"].(map[string]any)
	if str(b["requirementId"]) != item.ID || str(b["stage"]) != r.Stage || s.ExecutionAccountRef != r.Requested.AccountRef {
		return o, fmt.Errorf("原生阶段绑定不一致")
	}
	o.SessionID = sid
	cmd, e := c.Store().GetCommand(ctx, stageCommandID(r))
	if e != nil {
		return o, e
	}
	if cmd == nil || cmd.SessionID != sid {
		if time.Now().UnixMilli()-r.UpdatedAt > 60000 && s.ActiveTurn == nil && s.State == "idle" {
			o.State = "not_started"
			o.Reason = "未确认原生指令，未重新派发"
		}
		return o, nil
	}
	o.TurnID = str(cmd.Result["turnId"])
	if o.TurnID == "" {
		if cmd.Status == "failed" && s.ActiveTurn == nil && s.State == "idle" {
			o.State = "not_started"
			o.Reason = "原生命令失败，已确认会话空闲"
		} else if time.Now().UnixMilli()-r.UpdatedAt > 60000 {
			o.CurrentAction = "等待确认原生命令的轮次；保留工作区"
			o.LastActivityAt = r.CreatedAt
		}
		return o, nil
	}
	if r.TurnID != "" && r.TurnID != o.TurnID {
		return o, fmt.Errorf("当前阶段回执轮次不一致")
	}
	observed, _ := s.RuntimeBinding["requirementStageObserved"].(map[string]any)
	if str(observed["turnId"]) == o.TurnID {
		o.NativeThreadID = str(observed["threadId"])
		identity := &requirements.StageIdentity{Provider: "codex", AccountRef: str(observed["accountRef"]), ServiceTier: str(observed["serviceTier"]), ReasoningEffort: str(observed["reasoningEffort"]), EvidenceSource: "codex.thread + verified account"}
		identity.Sandbox = str(observed["sandbox"])
		identity.ApprovalPolicy = str(observed["approvalPolicy"])
		if v, ok := observed["networkAccess"].(bool); ok {
			identity.NetworkAccess = &v
		}
		if str(s.RuntimeBinding["stageCanonicalTurnId"]) == o.TurnID {
			model := stageRolloutModel(ctx, observed, str(s.RuntimeBinding["stageNativeTurnId"]))
			if model != "" {
				identity.Model = model
				identity.EvidenceSource += " + rollout.turn_context"
			}
		}
		o.Observed = identity
		if identity.Model != "" && identity.Model != r.Requested.Model && r.ControlIntent == "" {
			o.State = "halt"
			o.Reason = "实际原生模型与本阶段指定的模型不一致"
			return o, nil
		}
	}
	snap, e := c.Store().GetSnapshot(ctx, sid)
	if e != nil {
		return o, e
	}
	// Replay canonical events in sequence; cursor advances only with their outputs.
	events, e := c.Store().ListEvents(ctx, sid, r.Cursor, nil, 512)
	if e != nil {
		return o, e
	}
	work := newWorkSteps(item.Steps)
	var terminal string
	for _, ev := range events {
		o.Cursor = ev.Seq
		if ev.TurnID != o.TurnID {
			continue
		}
		before := len(o.Updates)
		switch ev.Type {
		case "turn.started":
			if r.Stage == "do" {
				o.Updates = append(o.Updates, requirements.ProgressUpdate{Kind: "turn.started", StepIndex: -1, Note: "原生执行轮次已开始"})
			}
		case "interaction.requested":
			o.CurrentAction = "等待原生权限审批或用户输入"
			o.NextAction = "打开本阶段 Work 会话处理"
			o.LastActivityAt = ev.At
		case "interaction.resolved":
			o.CurrentAction = "原生交互已处理"
			o.LastActivityAt = ev.At
		case "turn.completed", "turn.failed", "turn.interrupted":
			terminal = ev.Type
		case "timeline.item.started", "timeline.item.completed", "timeline.item.updated":
			us, _ := work.timeline(ev)
			for _, u := range us {
				if u.Note != "" {
					o.CurrentAction = summaryText(u.Note)
					o.NextAction = summaryText(u.NextAction)
					o.LastActivityAt = ev.At
				}
			}
			if r.Stage == "do" {
				for _, u := range us {
					u.Note = summaryText(u.Note)
					u.CurrentAction = summaryText(u.CurrentAction)
					u.NextAction = summaryText(u.NextAction)
					u.InputSummary = summaryText(u.InputSummary)
					u.OutputSummary = summaryText(u.OutputSummary)
					u.BlockedReason = summaryText(u.BlockedReason)
					o.Updates = append(o.Updates, u)
				}
			}
		}
		for i := before; i < len(o.Updates); i++ {
			o.Updates[i].StageEventSeq = ev.Seq
		}
	}
	if o.Cursor == 0 {
		o.Cursor = r.Cursor
	}
	o.Subagents = stageSubagents(snap, o.TurnID, o.NativeThreadID, r.Subagents)
	if terminal == "" && o.Cursor >= snap.ThroughSeq && snap.ActiveTurn == nil {
		if ev, ok := recordedTerminal(ctx, c, requirements.Requirement{SessionID: sid, TurnID: o.TurnID}, snap); ok {
			terminal = ev.Type
		}
	}
	if terminal != "" {
		if o.NativeThreadID == "" && terminal == "turn.failed" && str(s.RuntimeBinding["nativeSessionId"]) == "" {
			o.State = "not_started"
			o.Reason = "阶段在建立原生线程之前失败"
			return o, nil
		}
		quiet, proofErr := c.RequirementStageQuiescent(ctx, sid, o.TurnID, stageChildIDs(r), r.ControlIntent != "")
		if proofErr != nil || !quiet {
			o.State = "draining"
			o.CurrentAction = "等待原生子线程与后台终端静止"
			if proofErr != nil {
				o.CurrentAction += " · " + summaryText(proofErr.Error())
			}
			if o.CurrentAction == r.CurrentAction {
				o.LastActivityAt = r.LastActivityAt
			} else {
				o.LastActivityAt = time.Now().UnixMilli()
			}
			return o, nil
		}
	}
	switch terminal {
	case "turn.failed":
		o.State = "failed"
		o.Reason = "原生阶段执行失败"
		if snap.FailedTurn != nil && snap.FailedTurn.TurnID == o.TurnID {
			o.Reason = summaryText(fmt.Sprint(snap.FailedTurn.Error))
		}
	case "turn.interrupted":
		o.State = "interrupted"
	case "turn.completed":
		if r.Stage == "review" {
			if item.ReviewSnapshot == nil || item.ReviewSnapshot.CommitSHA != r.CandidateSHA {
				o.State = "blocked"
				o.Reason = "当前固定候选已变化"
				break
			}
			if err := verifyStageReviewDirectory(ctx, s.ProjectPath, r.CandidateSHA, item.ReviewSnapshot.BaseSHA); err != nil {
				o.State = "blocked"
				o.Reason = err.Error()
				break
			}
		}
		if r.ControlIntent != "" {
			o.State = "completed"
			break
		}
		facts, e := recordedTurnFacts(ctx, c, snap, o.TurnID)
		if e != nil {
			return o, e
		}
		o.HadWork = facts.hadWork
		o.Final = facts.final
		o.State = "completed"
		if r.Stage == "do" {
			o.Summary = summaryText(facts.final)
		} else {
			var v struct {
				Summary      string `json:"summary"`
				CandidateSHA string `json:"candidateSha"`
				Verdict      string `json:"verdict"`
			}
			raw := strings.TrimSpace(facts.final)
			raw = strings.TrimPrefix(raw, "\x60\x60\x60json")
			raw = strings.TrimSuffix(raw, "\x60\x60\x60")
			if json.Unmarshal([]byte(strings.TrimSpace(raw)), &v) != nil || strings.TrimSpace(v.Summary) == "" || r.Stage == "review" && v.CandidateSHA != r.CandidateSHA {
				o.State = "blocked"
				o.Reason = "原生最终输出缺少有效结构化方案、结论或匹配的固定 SHA"
			} else if sensitiveText.MatchString(v.Summary) {
				o.State = "blocked"
				o.Reason = "阶段报告包含敏感信息，无法作为交接证据，请提供脱敏结论"
			} else {
				o.Summary = stageSummary(v.Summary)
				o.Verdict = v.Verdict
			}
		}
	}
	return o, nil
}
func stageSummary(s string) string {
	if sensitiveText.MatchString(s) {
		return "摘要包含敏感信息，已隐藏"
	}
	return clip(strings.TrimSpace(s), 12000)
}
func stageRolloutModel(ctx context.Context, b map[string]any, nativeID string) string {
	if nativeID == "" {
		return ""
	}
	home, e := filepath.EvalSymlinks(str(b["codexHome"]))
	if e != nil {
		return ""
	}
	path, e := filepath.EvalSymlinks(str(b["rolloutPath"]))
	if e != nil || !strings.HasPrefix(path, home+string(os.PathSeparator)) {
		return ""
	}
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 1<<20)
	var h struct {
		Type    string
		Payload struct{ ID string }
	}
	valid := sc.Scan() && json.Unmarshal(sc.Bytes(), &h) == nil && h.Type == "session_meta" && h.Payload.ID == str(b["threadId"])
	f.Close()
	if !valid {
		return ""
	}
	models, e := codexrollout.ReadModels(ctx, path, []string{nativeID})
	if e != nil {
		return ""
	}
	return models[nativeID]
}
func stageSubagents(snap *chatruntime.Snapshot, turnID, parent string, history []requirements.StageSubagent) []requirements.StageSubagent {
	if parent == "" {
		return nil
	}
	out := append([]requirements.StageSubagent{}, history...)
	for _, it := range snap.Timeline {
		if it.TurnID != turnID || it.Kind != "subagent" || str(it.Detail["senderThreadId"]) != parent || str(it.Detail["tool"]) != "spawnAgent" {
			continue
		}
		ids, _ := it.Detail["receiverThreadIds"].([]any)
		for _, v := range ids {
			child := str(v)
			if child == "" || child == parent {
				continue
			}
			found := false
			for i := range out {
				if out[i].ThreadID == child {
					found = true
					break
				}
			}
			if !found {
				out = append(out, requirements.StageSubagent{ParentThreadID: parent, ThreadID: child})
			}
		}
	}
	return out
}
func (d *WorkDispatcher) StopStage(ctx context.Context, r requirements.StageRun) (requirements.StageObservation, error) {
	var o requirements.StageObservation
	c, e := d.stageChat()
	if e != nil {
		return o, e
	}
	sid := stageSessionID(r)
	s, e := c.Store().RequireSession(ctx, sid)
	if e != nil {
		return o, e
	}
	cmd, e := c.Store().GetCommand(ctx, stageCommandID(r))
	if e != nil {
		return o, e
	}
	if cmd == nil || cmd.SessionID != sid {
		return o, fmt.Errorf("%w: 原生指令尚未确认", requirements.ErrConflict)
	}
	tid := str(cmd.Result["turnId"])
	if tid == "" || r.TurnID != "" && r.TurnID != tid {
		return o, fmt.Errorf("%w: 原生轮次尚未确认", requirements.ErrConflict)
	}
	o.SessionID, o.TurnID = sid, tid
	if s.ActiveTurn != nil && s.ActiveTurn.TurnID == tid {
		_, e = c.DispatchRequirementStageCommand(ctx, sid, map[string]any{"type": "turn.interrupt", "commandId": r.ID + ":interrupt", "payload": map[string]any{}})
		if e != nil {
			return o, e
		}
	}
	deadline, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		snap, e := c.Store().GetSnapshot(deadline, sid)
		if e != nil {
			return o, e
		}
		quiet, proofErr := c.RequirementStageQuiescent(deadline, sid, tid, stageChildIDs(r), true)
		if proofErr != nil {
			return o, fmt.Errorf("%w: 子树静止待确认：%s", requirements.ErrConflict, summaryText(proofErr.Error()))
		}
		if quiet && snap.ActiveTurn == nil {
			if ev, ok := recordedTerminal(deadline, c, requirements.Requirement{SessionID: sid, TurnID: tid}, snap); ok {
				o.State = strings.TrimPrefix(ev.Type, "turn.")
				return o, nil
			}
		}
		select {
		case <-deadline.Done():
			return o, fmt.Errorf("%w: 中断已请求，等待原生终态确认", requirements.ErrConflict)
		case <-ticker.C:
		}
	}
}

func (d *WorkDispatcher) VerifyStageStopped(ctx context.Context, r requirements.StageRun) error {
	c, e := d.stageChat()
	if e != nil {
		return e
	}
	sid := stageSessionID(r)
	sess, e := c.Store().GetSession(ctx, sid)
	if e != nil {
		return e
	}
	if sess == nil {
		return nil
	}
	if sess.ActiveTurn != nil || sess.State != "idle" && sess.State != "closed" {
		return fmt.Errorf("%w: 原生会话仍有未结束的轮次", requirements.ErrConflict)
	}
	cmd, e := c.Store().GetCommand(ctx, stageCommandID(r))
	if e != nil {
		return e
	}
	if cmd == nil {
		return nil
	}
	if cmd.SessionID != sid {
		return fmt.Errorf("%w: 原生命令绑定不一致", requirements.ErrConflict)
	}
	if cmd.Status == "failed" {
		return nil
	}
	turn := str(cmd.Result["turnId"])
	if turn == "" {
		return fmt.Errorf("%w: 原生命令结果待确认", requirements.ErrConflict)
	}
	snap, e := c.Store().GetSnapshot(ctx, sid)
	if e != nil {
		return e
	}
	if _, ok := recordedTerminal(ctx, c, requirements.Requirement{SessionID: sid, TurnID: turn}, snap); !ok {
		return fmt.Errorf("%w: 本轮原生终态尚未确认", requirements.ErrConflict)
	}
	quiet, e := c.RequirementStageQuiescent(ctx, sid, turn, stageChildIDs(r), false)
	if e != nil {
		return e
	}
	if !quiet {
		return fmt.Errorf("%w: 原生子树仍有活动", requirements.ErrConflict)
	}
	return nil
}

func stageChildIDs(r requirements.StageRun) []string {
	ids := make([]string, 0, len(r.Subagents))
	for _, v := range r.Subagents {
		if v.ThreadID != "" {
			ids = append(ids, v.ThreadID)
		}
	}
	return ids
}

package requirementruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

func (d *WorkDispatcher) ObserveStage(ctx context.Context, item requirements.Requirement, r requirements.StageRun) (requirements.StageObservation, error) {
	var o requirements.StageObservation
	c, e := d.stageChat()
	if e != nil {
		return o, e
	}
	s, cmd, e := d.stageRecords(ctx, c, item, r)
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
	sid := s.SessionID
	o.SessionID = sid
	if cmd == nil {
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
	snap, e := c.UnderlyingStore().ReadStageSnapshot(ctx, s)
	if e != nil {
		return o, e
	}
	last, e := stageTerminal(ctx, c, s, cmd, snap)
	if e != nil {
		return o, e
	}
	if last.StageOutcomeUnknown(s) {
		return unconfirmedStage(s, last.EventEnvelope)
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
			model := d.stageRolloutModel(ctx, r.Requested.AccountRef, observed, str(s.RuntimeBinding["stageNativeTurnId"]))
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
	// Do not replay another attempt or a history import after the terminal.
	through := snap.ThroughSeq
	if last.Type != "" {
		through = last.Seq
	}
	o.Cursor = max(r.Cursor, cmd.AcceptedSeq)
	events, e := c.Store().ListEvents(ctx, sid, o.Cursor, &through, 512)
	if e != nil {
		return o, e
	}
	work := newWorkSteps(item.Steps)
	work.stageDo = r.Stage == "do"
	var terminal string
	var children []chatruntime.EventEnvelope
	for _, ev := range events {
		o.Cursor = ev.Seq
		if ev.SessionID != sid || ev.TurnID != o.TurnID || ev.RunID != cmd.Result["runId"] || ev.Source.Provider != s.Provider {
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
		case "turn.completed", "turn.failed", "turn.interrupted", "run.lost":
			if ev.EventID != last.EventID || ev.RunID != last.RunID {
				return requirements.StageObservation{}, fmt.Errorf("%w: 原生轮次终态不一致", requirements.ErrConflict)
			}
			terminal = last.Type
		case "timeline.item.started", "timeline.item.completed", "timeline.item.updated":
			entry, _ := ev.Payload["item"].(map[string]any)
			if ev.ItemID == "" || entry["id"] != ev.ItemID || entry["turnId"] != o.TurnID {
				return requirements.StageObservation{}, fmt.Errorf("%w: 原生条目与阶段轮次不匹配", requirements.ErrConflict)
			}
			detail, _ := entry["detail"].(map[string]any)
			if (entry["kind"] == "message" || entry["kind"] == "plan") && chatruntime.StageDerivedReport(ev.Payload, detail) {
				continue
			}
			if entry["kind"] == "subagent" {
				children = append(children, ev)
			}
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
					sanitizeProgress(&u)
					o.Updates = append(o.Updates, u)
				}
			}
		}
		for i := before; i < len(o.Updates); i++ {
			o.Updates[i].StageEventSeq = ev.Seq
		}
	}
	if o.Cursor >= through {
		terminal = last.Type
	}
	items := chatruntime.ProjectTimeline(children)
	if terminal != "" {
		items = last.Items
	}
	o.Subagents = stageSubagents(items, o.TurnID, o.NativeThreadID, r.Subagents)
	if terminal != "" {
		if o.NativeThreadID == "" && terminal == "turn.failed" && str(s.RuntimeBinding["nativeSessionId"]) == "" {
			o.State = "not_started"
			o.Reason = "阶段在建立原生线程之前失败"
			return o, nil
		}
		if o.Subagents != nil {
			r.Subagents = o.Subagents
		}
		quiet, proofErr := c.RequirementStageQuiescent(ctx, s, cmd, stageChildIDs(r), r.ControlIntent != "")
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
		facts := stageTurnFacts(last.Items, r.Stage == "plan" || r.Stage == "review")
		o.HadWork = facts.hadWork
		o.Final = facts.final
		o.State = "completed"
		if r.Stage == "do" {
			o.Summary = summaryText(facts.final)
		} else {
			summary, verdict, err := parseStageReport(r.Stage, r.CandidateSHA, facts.final)
			if err != nil {
				o.State = "blocked"
				o.Reason = err.Error()
			} else {
				o.Summary = summary
				o.Verdict = verdict
			}
		}
	}
	return o, nil
}

// Reports consist of one terminal JSON object. Reject duplicate, unknown or
// non-string fields so a candidate hash or verdict cannot be reinterpreted.
func parseStageReport(stage, candidate, content string) (string, string, error) {
	invalid := fmt.Errorf("原生最终输出缺少有效结构化方案、结论或匹配的固定 SHA")
	raw := strings.TrimSpace(content)
	if strings.HasPrefix(raw, "```json") && strings.HasSuffix(raw, "```") {
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "```json"), "```"))
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	opening, err := dec.Token()
	if err != nil || opening != json.Delim('{') {
		return "", "", invalid
	}
	fields := map[string]string{}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return "", "", invalid
		}
		if _, seen := fields[key]; seen {
			return "", "", invalid
		}
		if key != "summary" && (stage != "review" || (key != "candidateSha" && key != "verdict")) {
			return "", "", invalid
		}
		value, err := dec.Token()
		str, ok := value.(string)
		if err != nil || !ok {
			return "", "", invalid
		}
		fields[key] = str
	}
	closing, err := dec.Token()
	if err != nil || closing != json.Delim('}') {
		return "", "", invalid
	}
	if _, err = dec.Token(); err != io.EOF {
		return "", "", invalid
	}
	summary, verdict := strings.TrimSpace(fields["summary"]), fields["verdict"]
	switch stage {
	case "plan":
		if len(fields) != 1 || summary == "" {
			return "", "", invalid
		}
	case "review":
		if len(fields) != 3 || summary == "" || candidate == "" || fields["candidateSha"] != candidate || (verdict != "approve" && verdict != "changes_requested") {
			return "", "", invalid
		}
	default:
		return "", "", invalid
	}
	if requirements.SensitiveSummary(summary) {
		return "", "", fmt.Errorf("阶段报告包含敏感信息，无法作为交接证据，请提供脱敏结论")
	}
	return stageSummary(summary), verdict, nil
}
func stageSummary(s string) string {
	if requirements.SensitiveSummary(s) {
		return "摘要包含敏感信息，已隐藏"
	}
	return clip(strings.TrimSpace(s), 12000)
}

// A managed account's sessions link is created by accountprojection and points
// to the host Codex sessions directory. No other symlink target may extend the
// evidence boundary. Open relative to the accepted root so a nested link cannot
// escape it between validation and reading the header or model.
func (d *WorkDispatcher) openStageRollout(account, home, path string) (*os.File, error) {
	if !filepath.IsAbs(home) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, os.ErrInvalid
	}
	// thread/start reports a projected path; thread/resume can return the same
	// rollout's physical path. Only the verified managed sessions link below
	// entitles either spelling to resolve to the configured host sessions root.
	rel, err := filepath.Rel(home, path)
	physical := err != nil || !filepath.IsLocal(rel)
	tree, name := "sessions", ""
	if !physical {
		var ok bool
		tree, name, ok = strings.Cut(rel, string(os.PathSeparator))
		if !ok || (tree != "sessions" && tree != "archived_sessions") {
			return nil, os.ErrPermission
		}
	}
	rootDir := filepath.Join(home, tree)
	info, err := os.Lstat(rootDir)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		nativeConfigDir := providerroot.ConfigDir("codex")
		projection := sessionread.ResolveAccountRuntimeDir(d.AIHomeDir, "codex", account)
		if tree != "sessions" || projection == "" || !chatruntime.IsPublicAccountRef(account) || filepath.Clean(home) != filepath.Join(projection, nativeConfigDir) || !filepath.IsAbs(d.HostHomeDir) {
			return nil, os.ErrPermission
		}
		host, err := filepath.EvalSymlinks(d.HostHomeDir)
		if err != nil {
			return nil, err
		}
		target, err := filepath.EvalSymlinks(rootDir)
		if err != nil || target != filepath.Join(host, nativeConfigDir, "sessions") {
			return nil, os.ErrPermission
		}
		if physical {
			name, err = filepath.Rel(target, path)
			if err != nil {
				return nil, os.ErrPermission
			}
		}
		rootDir = target
		info, err = os.Lstat(target)
		if err != nil || !info.IsDir() {
			return nil, os.ErrPermission
		}
	} else if physical || !info.IsDir() {
		return nil, os.ErrPermission
	}
	if !filepath.IsLocal(name) || name == "." || filepath.Ext(name) != ".jsonl" {
		return nil, os.ErrPermission
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	openedRoot, err := root.Stat(".")
	if err != nil || !os.SameFile(info, openedRoot) {
		return nil, os.ErrPermission
	}
	info, err = root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, os.ErrPermission
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		f.Close()
		return nil, os.ErrPermission
	}
	return f, nil
}
func (d *WorkDispatcher) stageRolloutModel(ctx context.Context, account string, b map[string]any, nativeID string) string {
	thread := str(b["threadId"])
	if thread == "" || nativeID == "" || str(b["accountRef"]) != account {
		return ""
	}
	file, err := d.openStageRollout(account, str(b["codexHome"]), str(b["rolloutPath"]))
	if err != nil {
		return ""
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 4096), 1<<20)
	var h struct {
		Type    string
		Payload struct{ ID string }
	}
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &h) != nil || h.Type != "session_meta" || h.Payload.ID != thread {
		return ""
	}
	model, err := codexrollout.ReadFileModel(ctx, file, nativeID)
	if err != nil {
		return ""
	}
	return model
}
func stageSubagents(items []chatruntime.TimelineItem, turnID, parent string, history []requirements.StageSubagent) []requirements.StageSubagent {
	if parent == "" {
		return history
	}
	out := append([]requirements.StageSubagent{}, history...)
	for _, it := range items {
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
func (d *WorkDispatcher) StopStage(ctx context.Context, item requirements.Requirement, r requirements.StageRun) (requirements.StageObservation, error) {
	var o requirements.StageObservation
	c, e := d.stageChat()
	if e != nil {
		return o, e
	}
	s, cmd, e := d.stageRecords(ctx, c, item, r)
	if e != nil {
		return o, e
	}
	if cmd == nil || s == nil || r.ControlIntent == "" {
		return o, fmt.Errorf("%w: 原生指令尚未确认", requirements.ErrConflict)
	}
	sid := s.SessionID
	tid := str(cmd.Result["turnId"])
	if tid == "" {
		return o, fmt.Errorf("%w: 原生轮次尚未确认", requirements.ErrConflict)
	}
	o.SessionID, o.TurnID = sid, tid
	deadline, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	var sentID string
	for {
		if s.ActiveTurn != nil {
			input, err := chatruntime.StageInterruptInput(s, cmd)
			if err != nil {
				return o, fmt.Errorf("%w: 原生中断目标不匹配", requirements.ErrConflict)
			}
			if input != nil && str(input["commandId"]) != sentID {
				result, err := c.DispatchRequirementStageCommand(deadline, sid, input)
				if err != nil {
					return o, err
				}
				receipt, _ := result["result"].(map[string]any)
				if result["sessionId"] != sid || result["commandId"] != input["commandId"] || receipt["turnId"] != tid || receipt["runId"] != cmd.Result["runId"] || receipt["state"] != "interrupting" {
					return o, fmt.Errorf("%w: 原生中断回执尚未确认", requirements.ErrConflict)
				}
				sentID = str(input["commandId"])
			}
		} else {
			snap, err := c.UnderlyingStore().ReadStageSnapshot(deadline, s)
			if err != nil {
				return o, err
			}
			ev, err := stageTerminal(deadline, c, s, cmd, snap)
			if err != nil {
				return o, err
			}
			if ev.StageOutcomeUnknown(s) {
				return unconfirmedStage(s, ev.EventEnvelope)
			}
			if ev.Type != "" {
				r.Subagents = stageSubagents(ev.Items, tid, r.NativeThreadID, r.Subagents)
				quiet, proofErr := c.RequirementStageQuiescent(deadline, s, cmd, stageChildIDs(r), true)
				if proofErr != nil {
					return o, fmt.Errorf("%w: 子树静止待确认：%s", requirements.ErrConflict, summaryText(proofErr.Error()))
				}
				if quiet {
					o.State = strings.TrimPrefix(ev.Type, "turn.")
					return o, nil
				}
			}
		}
		select {
		case <-deadline.Done():
			return o, fmt.Errorf("%w: 中断已请求，等待原生终态确认", requirements.ErrConflict)
		case <-ticker.C:
		}
		s, e = c.Store().RequireSession(deadline, sid)
		if e != nil {
			return o, e
		}
	}
}

func (d *WorkDispatcher) VerifyStageStopped(ctx context.Context, item requirements.Requirement, r requirements.StageRun) error {
	return d.verifyStageStopped(ctx, item, r, false)
}

// VerifyReviewRetry requires a previously executed, terminal review. A command
// that never started can be eligible for replan, but cannot authorize this retry.
func (d *WorkDispatcher) VerifyReviewRetry(ctx context.Context, item requirements.Requirement, r requirements.StageRun) error {
	if r.Stage != "review" || r.SessionID == "" || r.TurnID == "" || r.NativeThreadID == "" {
		return fmt.Errorf("%w: 缺少原审核的会话、轮次或线程凭证", requirements.ErrConflict)
	}
	return d.verifyStageStopped(ctx, item, r, true)
}

func (d *WorkDispatcher) verifyStageStopped(ctx context.Context, item requirements.Requirement, r requirements.StageRun, reviewRetry bool) error {
	c, e := d.stageChat()
	if e != nil {
		return e
	}
	sess, cmd, e := d.stageRecords(ctx, c, item, r)
	if e != nil {
		return e
	}
	if sess == nil {
		return nil
	}
	if reviewRetry {
		observed, _ := sess.RuntimeBinding["requirementStageObserved"].(map[string]any)
		nativeTurn := str(sess.RuntimeBinding["stageNativeTurnId"])
		if sess.State != "idle" || sess.ActiveTurn != nil ||
			str(observed["accountRef"]) != r.Requested.AccountRef || str(observed["threadId"]) != r.NativeThreadID || str(observed["turnId"]) != r.TurnID ||
			str(sess.RuntimeBinding["stageCanonicalTurnId"]) != r.TurnID || nativeTurn == "" {
			return fmt.Errorf("%w: 原审核账号、线程、轮次或空闲状态未确认", requirements.ErrConflict)
		}
		model := d.stageRolloutModel(ctx, r.Requested.AccountRef, observed, nativeTurn)
		if model == "" || model != r.Requested.Model {
			return fmt.Errorf("%w: 原审核轮次的模型凭证缺失或不匹配", requirements.ErrConflict)
		}
	}
	if sess.ActiveTurn != nil || sess.State != "idle" && sess.State != "closed" {
		return fmt.Errorf("%w: 原生会话仍有未结束的轮次", requirements.ErrConflict)
	}
	if cmd == nil {
		return nil
	}
	turn := str(cmd.Result["turnId"])
	if cmd.Status == "failed" && turn == "" {
		return nil
	}
	if turn == "" {
		return fmt.Errorf("%w: 原生命令结果待确认", requirements.ErrConflict)
	}
	snap, e := c.UnderlyingStore().ReadStageSnapshot(ctx, sess)
	if e != nil {
		return e
	}
	terminal, e := stageTerminal(ctx, c, sess, cmd, snap)
	if e != nil {
		return e
	}
	if terminal.Type == "" || terminal.StageOutcomeUnknown(sess) || (reviewRetry && terminal.Type != "turn.completed" && terminal.Type != "turn.failed") {
		return fmt.Errorf("%w: 本轮原生终态尚未确认", requirements.ErrConflict)
	}
	r.Subagents = stageSubagents(terminal.Items, turn, r.NativeThreadID, r.Subagents)
	quiet, e := c.RequirementStageQuiescent(ctx, sess, cmd, stageChildIDs(r), false)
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

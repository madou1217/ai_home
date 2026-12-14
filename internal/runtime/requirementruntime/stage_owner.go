package requirementruntime

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

type stageOwner struct {
	sessionID, projectPath, mode string
	parentTurn, parentThread     string
	binding                      map[string]any
}

// Derive the session and checkout from the durable claim, never from the
// session ID supplied to the dispatcher. This must not create a review view.
func (d *WorkDispatcher) stageOwner(item requirements.Requirement, r requirements.StageRun) (stageOwner, error) {
	origin, err := item.StageSessionOrigin(r)
	if err != nil {
		return stageOwner{}, err
	}
	owner := d.frozenStageOwner(item, r, requirements.StageSessionID(origin))
	if origin != r.ID {
		previous := &item.StageRuns[len(item.StageRuns)-2]
		owner.parentTurn, owner.parentThread = previous.TurnID, previous.NativeThreadID
	}
	return owner, nil
}

// Session configuration is frozen at the first claim. This helper alone does
// not establish control: only stageOwner validates the active claim and parent.
func (d *WorkDispatcher) frozenStageOwner(item requirements.Requirement, r requirements.StageRun, sid string) stageOwner {
	owner := stageOwner{sessionID: sid, projectPath: item.WorkspacePath, mode: "plan"}
	switch r.Stage {
	case "do":
		owner.mode = requirementExecutionApprovalMode
	case "review":
		owner.projectPath = filepath.Join(d.AIHomeDir, "requirement-stage-views", sid)
	}
	spec := r.Requested
	owner.binding = map[string]any{
		"requirementId": item.ID, "stage": r.Stage, "accountRef": spec.AccountRef, "model": spec.Model,
		"reasoningEffort": spec.ReasoningEffort, "serviceTier": spec.ServiceTier,
		"developerInstructions": spec.DeveloperInstructions, "approvalMode": owner.mode,
	}
	return owner
}

func (owner stageOwner) checkSession(s *chatruntime.Session) error {
	stage, _ := s.RuntimeBinding["requirementStage"].(map[string]any)
	policy, marked := s.Policy["requirementStage"]
	if s.SessionID != owner.sessionID || s.Provider != "codex" || chatruntime.IsChatSession(s) ||
		s.ExecutionAccountRef == "" || s.ExecutionAccountRef != owner.binding["accountRef"] ||
		s.ProjectPath == "" || s.ProjectPath != owner.projectPath || marked && !chatruntime.CanonicalJSONEquals(policy, stage) {
		return fmt.Errorf("%w: 原生阶段账号、工作区或会话不匹配", requirements.ErrConflict)
	}
	for key, want := range owner.binding {
		got, present := stage[key]
		// Legacy sessions use the driver's original, more restrictive default.
		if key == "approvalMode" && !present {
			continue
		}
		if got != want {
			return fmt.Errorf("%w: 原生阶段冻结配置不匹配", requirements.ErrConflict)
		}
	}
	return nil
}

func (owner stageOwner) ownsCommand(cmd *chatruntime.Command, r requirements.StageRun) bool {
	return cmd.CommandID == stageCommandID(r) && cmd.SessionID == owner.sessionID && cmd.Type == "turn.submit"
}

// Only compare the parent's final thread before submitting the next turn.
// Once the new turn starts, a context overflow can legitimately replace it.
func (owner stageOwner) canContinue(s *chatruntime.Session) bool {
	obs, _ := s.RuntimeBinding["requirementStageObserved"].(map[string]any)
	return owner.parentTurn != "" && owner.parentThread != "" && obs["accountRef"] == s.ExecutionAccountRef &&
		obs["turnId"] == owner.parentTurn && obs["threadId"] == owner.parentThread &&
		s.RuntimeBinding["nativeSessionId"] == owner.parentThread && s.RuntimeBinding["stageCanonicalTurnId"] == owner.parentTurn
}

// Absence before dispatch is distinct from contradictory evidence. A resume
// can already own a session while its new submit command does not yet exist.
func (d *WorkDispatcher) stageRecords(ctx context.Context, c *chatruntime.Service, item requirements.Requirement, r requirements.StageRun) (*chatruntime.Session, *chatruntime.Command, error) {
	owner, err := d.stageOwner(item, r)
	if err != nil {
		return nil, nil, err
	}
	s, err := c.Store().GetSession(ctx, owner.sessionID)
	if err != nil {
		return nil, nil, err
	}
	if s != nil {
		if err := owner.checkSession(s); err != nil {
			return nil, nil, err
		}
	}
	cmd, err := c.Store().GetCommand(ctx, stageCommandID(r))
	if err != nil {
		return nil, nil, err
	}
	if cmd != nil && (s == nil || !owner.ownsCommand(cmd, r)) {
		return nil, nil, fmt.Errorf("%w: 原生指令不属于当前阶段会话", requirements.ErrConflict)
	}
	var turn, run string
	if cmd != nil {
		turn, run = str(cmd.Result["turnId"]), str(cmd.Result["runId"])
	}
	if s != nil && turn == "" && (cmd == nil || cmd.Status == "failed") {
		if err := owner.verifyNoSubmission(ctx, c, s, cmd); err != nil {
			return nil, nil, err
		}
	}
	if r.TurnID != "" && r.TurnID != turn || turn == "" && (r.NativeThreadID != "" || len(r.Subagents) != 0) ||
		turn != "" && (run == "" || cmd.Status != "completed" || turn == owner.parentTurn) ||
		s != nil && s.ActiveTurn != nil && (turn == "" || s.ActiveTurn.TurnID != turn || s.ActiveTurn.RunID != run) {
		return nil, nil, fmt.Errorf("%w: 原生指令与阶段轮次不匹配", requirements.ErrConflict)
	}
	return s, cmd, nil
}

// A failed command without a receipt does not prove that the provider was
// never invoked. BeginTurn persists turn.queued *before* starting the driver.
// Require an intact, bounded pre-launch history; never infer safety from idle.
func (owner stageOwner) verifyNoSubmission(ctx context.Context, c *chatruntime.Service, s *chatruntime.Session, cmd *chatruntime.Command) error {
	unknown := fmt.Errorf("%w: 原生命令结果未确认，保留工作区且不重新派发", requirements.ErrConflict)
	if owner.parentTurn != "" {
		if !owner.canContinue(s) {
			return unknown
		}
	} else if str(s.RuntimeBinding["nativeSessionId"]) != "" || s.RuntimeBinding["requirementStageObserved"] != nil {
		return unknown
	}
	if cmd == nil {
		return nil
	}
	if cmd.Result["code"] == "chat_command_interrupted_by_restart" || cmd.Result["outcomeUnknown"] == true ||
		str(cmd.Result["code"]) == "" || cmd.AcceptedSeq < 0 || cmd.AcceptedSeq > s.LastEventSeq || s.LastEventSeq-cmd.AcceptedSeq > 64 {
		return unknown
	}
	events, err := c.Store().ListEvents(ctx, s.SessionID, cmd.AcceptedSeq, &s.LastEventSeq, 64)
	if err != nil {
		return err
	}
	if int64(len(events)) != s.LastEventSeq-cmd.AcceptedSeq {
		return unknown
	}
	for _, event := range events {
		if event.Type == "turn.queued" || event.TurnID != "" || event.RunID != "" {
			return unknown
		}
	}
	return nil
}

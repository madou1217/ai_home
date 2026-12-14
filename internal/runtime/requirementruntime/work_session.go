package requirementruntime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

type sessionTrace struct {
	events                                               sync.Mutex
	mu                                                   sync.Mutex
	requirementID                                        string
	chat                                                 ChatSessionPort
	cancel                                               func()
	steps                                                workSteps
	turnID, previousTurnID, terminal                     string
	lastSeq                                              int64
	work                                                 int
	paused, pausing, restored                            bool
	mirrorID, mirrorWSID, remoteMirrorID, remoteMirrorWS string
}

func (dispatcher *WorkDispatcher) trace(sessionID string) *sessionTrace {
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	return dispatcher.sessions[sessionID]
}

func (dispatcher *WorkDispatcher) watch(sessionID string, trace *sessionTrace) error {
	dispatcher.mu.Lock()
	if dispatcher.sessions[sessionID] != nil {
		dispatcher.mu.Unlock()
		return nil
	}
	dispatcher.sessions[sessionID] = trace
	dispatcher.mu.Unlock()
	cancel, err := trace.chat.Subscribe(sessionID, func(event chatruntime.EventEnvelope) {
		dispatcher.handleEvent(trace.requirementID, sessionID, event, trace.chat)
	})
	if err != nil {
		dispatcher.mu.Lock()
		if dispatcher.sessions[sessionID] == trace {
			delete(dispatcher.sessions, sessionID)
		}
		dispatcher.mu.Unlock()
		return err
	}
	trace.mu.Lock()
	trace.cancel = cancel
	trace.mu.Unlock()
	return nil
}

func (dispatcher *WorkDispatcher) unwatch(sessionID string, trace *sessionTrace) {
	dispatcher.mu.Lock()
	if dispatcher.sessions[sessionID] == trace {
		delete(dispatcher.sessions, sessionID)
	}
	dispatcher.mu.Unlock()
	trace.mu.Lock()
	cancel := trace.cancel
	trace.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Restore subscribes to the original execution server/session without resolving accounts or creating a session.
func (dispatcher *WorkDispatcher) Restore(ctx context.Context, item requirements.Requirement) error {
	if dispatcher.trace(item.SessionID) != nil {
		return nil
	}
	chat := dispatcher.Chat
	if item.AssignedServerProfileID != "" {
		remote, err := dispatcher.RemoteChats.For(ctx, item.AssignedServerProfileID)
		if err != nil {
			return err
		}
		chat = remote
	}
	if chat == nil {
		return fmt.Errorf("requirement_chat_unavailable")
	}
	snapshot, err := chat.GetSnapshot(ctx, item.SessionID)
	if err != nil {
		return err
	}
	if snapshot == nil {
		return fmt.Errorf("requirement_session_not_found")
	}
	trace := &sessionTrace{requirementID: item.ID, chat: chat, restored: true, paused: item.Status == requirements.StatusPaused && snapshot.State == "idle" && snapshot.ActiveTurn == nil,
		steps: newWorkSteps(item.Steps), turnID: item.TurnID}
	if snapshot.ActiveTurn != nil {
		if item.TurnID != "" && snapshot.ActiveTurn.TurnID != item.TurnID {
			return fmt.Errorf("原需求与会话当前轮次不一致，无法恢复控制")
		}
		trace.turnID = snapshot.ActiveTurn.TurnID
	}
	// The subscribe cursor is established before submission on Resume. Ignore old turns on remote SSE replay.
	trace.lastSeq = snapshot.ThroughSeq
	if item.WorkspaceKind == requirements.WorkspaceKindConnector {
		binding, _ := snapshot.Policy["requirementMirror"].(map[string]any)
		id, ws := str(binding["id"]), str(binding["workspaceId"])
		if id == "" || ws == "" {
			return fmt.Errorf("无法确认原执行会话的工作区镜像，尚未恢复")
		}
		if item.AssignedServerProfileID != "" {
			trace.remoteMirrorID = id
			trace.remoteMirrorWS = ws
		} else {
			trace.mirrorID = id
			trace.mirrorWSID = ws
		}
	}
	return dispatcher.watch(item.SessionID, trace)
}

func (dispatcher *WorkDispatcher) Interrupt(ctx context.Context, sessionID string) error {
	if dispatcher == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	chat := dispatcher.Chat
	if trace := dispatcher.trace(sessionID); trace != nil {
		chat = trace.chat
	}
	if chat == nil {
		return fmt.Errorf("requirement_chat_unavailable")
	}
	_, err := chat.DispatchCommand(ctx, sessionID, map[string]any{"commandId": fmt.Sprintf("%s:interrupt:%d", sessionID, time.Now().UnixNano()),
		"type": "turn.interrupt", "payload": map[string]any{}})
	return err
}

func (dispatcher *WorkDispatcher) Pause(ctx context.Context, sessionID string) error {
	trace := dispatcher.trace(sessionID)
	if trace == nil {
		return fmt.Errorf("requirement_session_not_found")
	}
	snapshot, err := trace.chat.GetSnapshot(ctx, sessionID)
	if err != nil {
		return err
	}
	if snapshot == nil {
		return fmt.Errorf("requirement_session_not_found")
	}
	trace.mu.Lock()
	if snapshot.ActiveTurn == nil && snapshot.State == "idle" {
		if trace.terminal != "" && trace.terminal != "turn.interrupted" {
			trace.mu.Unlock()
			return fmt.Errorf("原执行轮次已自然结束")
		}
		trace.paused = true
		trace.mu.Unlock()
		return nil
	}
	if snapshot.ActiveTurn == nil || (trace.turnID != "" && trace.turnID != snapshot.ActiveTurn.TurnID) {
		trace.mu.Unlock()
		return fmt.Errorf("无法确认原需求对应的活动轮次")
	}
	if trace.terminal != "" && !trace.paused {
		trace.mu.Unlock()
		return fmt.Errorf("执行轮次已结束")
	}
	trace.turnID = snapshot.ActiveTurn.TurnID
	trace.paused = false
	trace.terminal = ""
	send := !trace.pausing && !snapshot.ActiveTurn.InterruptRequested
	trace.pausing = true
	trace.mu.Unlock()
	if send {
		if err := dispatcher.Interrupt(ctx, sessionID); err != nil {
			trace.mu.Lock()
			trace.pausing = false
			trace.mu.Unlock()
			return err
		}
	}
	// Keep the pause intent if the caller times out: a delayed acknowledgement still belongs to this pause.
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	timer := time.NewTicker(150 * time.Millisecond)
	defer timer.Stop()
	for {
		trace.mu.Lock()
		paused, terminal := trace.paused, trace.terminal
		trace.mu.Unlock()
		if paused {
			return nil
		}
		if terminal != "" {
			return fmt.Errorf("执行轮次已结束（%s）", terminal)
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("等待原轮次确认中断: %w", wait.Err())
		case <-timer.C:
		}
	}
}

func turnPayload(prompt, model, effort, tier string) map[string]any {
	payload := map[string]any{"content": prompt, "model": model}
	if effort != "" {
		payload["reasoningEffort"] = effort
	}
	if tier != "" {
		payload["serviceTier"] = tier
	}
	return payload
}

func (dispatcher *WorkDispatcher) Resume(ctx context.Context, request requirements.ResumeRequest) error {
	if dispatcher == nil || strings.TrimSpace(request.SessionID) == "" {
		return fmt.Errorf("requirement_session_required")
	}
	if err := dispatcher.Restore(ctx, requirements.Requirement{ID: request.RequirementID, SessionID: request.SessionID,
		TurnID: request.PreviousTurnID, AssignedServerProfileID: request.ServerProfileID, WorkspaceKind: request.WorkspaceKind,
		Status: requirements.StatusPaused, Steps: request.Steps}); err != nil {
		return err
	}
	trace := dispatcher.trace(request.SessionID)
	snapshot, err := trace.chat.GetSnapshot(ctx, request.SessionID)
	if err != nil {
		return err
	}
	if snapshot == nil || snapshot.State != "idle" || snapshot.ActiveTurn != nil {
		return fmt.Errorf("原执行轮次尚未结束，无法继续")
	}
	trace.mu.Lock()
	if !trace.paused && trace.terminal == "" {
		trace.mu.Unlock()
		return fmt.Errorf("原执行会话尚未暂停")
	}
	trace.previousTurnID = trace.turnID
	if trace.previousTurnID == "" {
		trace.previousTurnID = request.PreviousTurnID
	}
	trace.turnID = ""
	trace.terminal = ""
	trace.work = 0
	trace.restored = false
	trace.paused = false
	trace.pausing = false
	trace.steps = newWorkSteps(request.Steps)
	if snapshot.ThroughSeq > trace.lastSeq {
		trace.lastSeq = snapshot.ThroughSeq
	}
	trace.mu.Unlock()
	_, err = trace.chat.DispatchCommand(ctx, request.SessionID, map[string]any{
		"commandId": fmt.Sprintf("%s:resume:%d", request.RequirementID, time.Now().UnixNano()),
		"type":      "turn.submit", "payload": turnPayload(request.Prompt, request.Model, request.Effort, request.ServiceTier)})
	if err != nil {
		trace.mu.Lock()
		trace.paused = true
		trace.mu.Unlock()
	}
	return err
}

// accept is called under the session lock. The sequence fence also rejects SSE replay after reconnect.
func (trace *sessionTrace) accept(event chatruntime.EventEnvelope) bool {
	if event.Seq > 0 && event.Seq <= trace.lastSeq {
		return false
	}
	if event.Seq > 0 {
		trace.lastSeq = event.Seq
	}
	if trace.paused || trace.terminal != "" || event.TurnID == "" || event.TurnID == trace.previousTurnID {
		return false
	}
	if trace.turnID == "" {
		// History import may publish item events while a submit is starting.
		if event.Type != "turn.queued" && event.Type != "turn.started" {
			return false
		}
		trace.turnID = event.TurnID
	}
	if trace.turnID != event.TurnID {
		return false
	}
	switch event.Type {
	case "turn.completed", "turn.failed", "turn.interrupted":
		trace.terminal = event.Type
		return true
	default:
		return !trace.pausing
	}
}

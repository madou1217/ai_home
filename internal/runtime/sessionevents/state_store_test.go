package sessionevents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStateStoreTransitionsAndPersistenceParity(t *testing.T) {
	aiHome := t.TempDir()
	now := int64(1700000100000)
	store := NewStateStore(StateStoreOptions{
		AIHomeDir: aiHome,
		Now:       func() time.Time { return time.UnixMilli(now) },
	})

	sess := StateSession{
		Provider:    "Claude",
		SessionID:   "sess-state-1",
		ProjectPath: "/tmp/proj",
	}

	res := store.Apply(StateEvent{
		Session:       sess,
		CorrelationID: "corr-1",
		EventID:       "ev-1",
		Type:          "session:turn-started",
		Source:        "official-hook",
		At:            now,
	})
	if !res.Accepted || res.State == nil || res.State.TurnState != "working" {
		t.Fatalf("turn-started 失败: %+v", res)
	}

	// 验证磁盘文件命名规则与 Node JSON.stringify({provider,sessionId,projectPath,projectDirName}) 完全一致
	expectedRaw := `{"provider":"claude","sessionId":"sess-state-1","projectPath":"/tmp/proj","projectDirName":""}`
	sum := sha256.Sum256([]byte(expectedRaw))
	statePath := filepath.Join(aiHome, "run", "provider-session-state", hex.EncodeToString(sum[:])+".json")
	rawBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("读取持久化状态失败 %s: %v", statePath, err)
	}
	var diskState map[string]any
	if err := json.Unmarshal(rawBytes, &diskState); err != nil {
		t.Fatalf("解析状态 JSON 失败: %v", err)
	}
	if diskState["turnState"] != "working" {
		t.Fatalf("磁盘状态 turnState = %v, want working", diskState["turnState"])
	}

	// question-opened 与通用 notice 不覆盖已有具体问题
	res = store.Apply(StateEvent{
		Session: sess,
		EventID: "ev-q1",
		Type:    "session:question-opened",
		At:      now + 10,
		Payload: map[string]any{"question": "Bash: rm -rf /tmp/x"},
	})
	if !res.Accepted || res.State.TurnState != "waiting" || res.State.Question == nil || res.State.Question.Question != "Bash: rm -rf /tmp/x" {
		t.Fatalf("question-opened 失败: %+v", res)
	}
	res = store.Apply(StateEvent{
		Session: sess,
		EventID: "ev-q2",
		Type:    "session:question-opened",
		At:      now + 20,
		Payload: map[string]any{"question": "Claude needs permission", "notice": true},
	})
	if !res.Accepted || res.State.Question.Question != "Bash: rm -rf /tmp/x" {
		t.Fatalf("notice=true 不应覆盖已有问题: %+v", res.State)
	}

	// 重复事件拦截
	dup := store.Apply(StateEvent{
		Session: sess,
		EventID: "ev-q2",
		Type:    "session:question-opened",
		At:      now + 21,
	})
	if dup.Accepted || dup.Reason != "duplicate_event" {
		t.Fatalf("期望 duplicate_event, got=%+v", dup)
	}

	// correlation 冲突拦截
	conflict := store.Apply(StateEvent{
		Session:       StateSession{Provider: "claude", SessionID: "sess-other"},
		CorrelationID: "corr-1",
		EventID:       "ev-conflict",
		Type:          "session:opened",
		At:            now + 30,
	})
	if conflict.Accepted || conflict.Reason != "correlation_conflict" {
		t.Fatalf("期望 correlation_conflict, got=%+v", conflict)
	}

	// pending 队列在 correlation 绑定后自动排空
	pendingRes := store.ApplyByCorrelation("corr-late", StateEvent{
		EventID: "ev-pending-1",
		Type:    "session:turn-completed",
		At:      now + 50,
	})
	if pendingRes.Accepted || pendingRes.Reason != "pending_correlation" {
		t.Fatalf("未绑定时应进入 pending_correlation: %+v", pendingRes)
	}
	if store.BindCorrelation("corr-late", StateSession{Provider: "codex", SessionID: "sess-late"}) {
		t.Fatal("新绑定不应冲突")
	}
	lateState, ok := store.Get(StateSession{Provider: "codex", SessionID: "sess-late"})
	if !ok || lateState.TurnState != "completed" {
		t.Fatalf("BindCorrelation 后应排空 pending 事件并变为 completed, got=%+v ok=%v", lateState, ok)
	}
}

func TestNormalizeRetryStatus(t *testing.T) {
	got := NormalizeRetryStatus(map[string]any{
		"attempt":      2,
		"maxAttempts":  "5",
		"retryAfterMs": 1500,
		"status":       429,
		"reason":       " rate_limit ",
		"message":      "retry soon",
	}, "Codex")
	if got.Type != "retry-status" || got.Provider != "codex" || got.Attempt != 2 || got.MaxAttempts != 5 {
		t.Fatalf("重试状态归一错误: %+v", got)
	}
	if got.RetryAfterMs == nil || *got.RetryAfterMs != 1500 || got.Status == nil || *got.Status != 429 {
		t.Fatalf("数值字段缺失: %+v", got)
	}
}

func TestWorkingSincePrefersLatestPreInvocation(t *testing.T) {
	cases := []struct {
		name  string
		state SessionState
		want  int64
	}{
		{
			name: "latest pre-invocation wins over stop and last event",
			state: SessionState{
				TurnState:      "working",
				LastEventAt:    1700000020000,
				RecentEventIds: []string{"agy:s1:PreInvocation:1700000000000", "agy:s1:Stop:1700000005000", "agy:s1:PreInvocation:1700000010000"},
			},
			want: 1700000010000,
		},
		{
			name: "no pre-invocation falls back to last event time",
			state: SessionState{
				TurnState:      "working",
				LastEventAt:    1700000020000,
				RecentEventIds: []string{"codebuddy:s1:Stop:1700000015000"},
			},
			want: 1700000020000,
		},
		{
			name: "malformed pre-invocation timestamp falls back to earlier valid one",
			state: SessionState{
				TurnState:      "working",
				LastEventAt:    1700000020000,
				RecentEventIds: []string{"agy:s1:PreInvocation:1700000010000", "agy:s1:PreInvocation:not-a-number"},
			},
			want: 1700000010000,
		},
		{
			name:  "empty state returns zero time",
			state: SessionState{TurnState: "working"},
			want:  0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := WorkingSince(tc.state)
			if tc.want == 0 {
				if !got.IsZero() {
					t.Fatalf("WorkingSince = %v, want zero", got)
				}
				return
			}
			if got.UnixMilli() != tc.want {
				t.Fatalf("WorkingSince = %d, want %d", got.UnixMilli(), tc.want)
			}
		})
	}
}

func TestSubagentHookEventsDoNotDriveParentTurnState(t *testing.T) {
	aiHome := t.TempDir()
	store := NewStateStore(StateStoreOptions{AIHomeDir: aiHome})
	sess := StateSession{Provider: "codex", SessionID: "sess-parent", ProjectPath: "/tmp/proj"}

	start := store.Apply(StateEvent{
		Session: sess, EventID: "ev-start", Type: "session:turn-started", EventName: "UserPromptSubmit", At: 1000,
	})
	if !start.Accepted || start.State.TurnState != "working" || start.State.TurnStartedAt != 1000 {
		t.Fatalf("turn-started = %+v", start.State)
	}

	// Subagent tool ticks reuse the parent session id; they must not move the
	// parent turn boundary while the turn is running.
	tick := store.Apply(StateEvent{
		Session: sess, EventID: "ev-sub-tick", Type: "session:turn-updated", EventName: "PostToolUse", At: 1500,
		Payload: map[string]any{"agent_id": "sub-1"},
	})
	if !tick.Accepted || tick.State.TurnState != "working" || tick.State.TurnStartedAt != 1000 {
		t.Fatalf("subagent tick changed parent turn: %+v", tick.State)
	}

	done := store.Apply(StateEvent{
		Session: sess, EventID: "ev-done", Type: "session:turn-completed", EventName: "Stop", At: 2000,
	})
	if done.State.TurnState != "completed" || done.State.TurnStartedAt != 0 {
		t.Fatalf("turn-completed = %+v", done.State)
	}

	// A subagent that keeps working after the parent turn failed/completed must
	// not revive the parent as working, while still being tracked as active.
	late := store.Apply(StateEvent{
		Session: sess, EventID: "ev-sub-late", Type: "session:turn-updated", EventName: "PostToolUse", At: 3000,
		Payload: map[string]any{"agent_id": "sub-1"},
	})
	if !late.Accepted || late.State.TurnState != "completed" {
		t.Fatalf("late subagent tick revived parent turn: %+v", late.State)
	}
	subStart := store.Apply(StateEvent{
		Session: sess, EventID: "ev-sub-start", Type: "session:turn-updated", EventName: "SubagentStart", At: 3100,
		Payload: map[string]any{"agent_id": "sub-2"},
	})
	if !subStart.Accepted || subStart.State.TurnState != "completed" || len(subStart.State.ActiveSubagents) != 1 {
		t.Fatalf("subagent start = %+v", subStart.State)
	}
}

func TestTurnBoundaryAtUsesTurnStartOrLegacyFallback(t *testing.T) {
	if got := (SessionState{TurnStartedAt: 1200, LastEventAt: 9000}).TurnBoundaryAt(); got != 1200 {
		t.Fatalf("TurnBoundaryAt = %d, want 1200", got)
	}
	if got := (SessionState{LastEventAt: 9000, LastEvent: &LastEventInfo{Type: "turn-started", At: 8000}}).TurnBoundaryAt(); got != 8000 {
		t.Fatalf("legacy turn-started boundary = %d, want 8000", got)
	}
	if got := (SessionState{LastEventAt: 9000, LastEvent: &LastEventInfo{Type: "turn-updated", At: 9000}}).TurnBoundaryAt(); got != 0 {
		t.Fatalf("late render-only tick boundary = %d, want 0", got)
	}
}

func TestPersistReconciledTurnStateUpdatesMatchingSnapshot(t *testing.T) {
	aiHome := t.TempDir()
	store := NewStateStore(StateStoreOptions{AIHomeDir: aiHome})
	sess := StateSession{Provider: "codex", SessionID: "sess-reconcile", ProjectPath: "/tmp/proj"}
	res := store.Apply(StateEvent{
		Session: sess, EventID: "ev-start", Type: "session:turn-started", EventName: "UserPromptSubmit", At: 1000,
	})
	if !res.Accepted || res.State == nil {
		t.Fatalf("turn-started failed: %+v", res)
	}
	reconciled := *res.State
	reconciled.TurnState = "failed"
	reconciled.Error = &StateError{Message: "unexpected status 503"}
	if !PersistReconciledTurnState(aiHome, reconciled) {
		t.Fatal("persist reconciled state failed")
	}
	reloaded, ok := NewStateStore(StateStoreOptions{AIHomeDir: aiHome}).Get(sess)
	if !ok || reloaded.TurnState != "failed" || reloaded.Error == nil || reloaded.Error.Message != "unexpected status 503" {
		t.Fatalf("reloaded state = %+v ok=%v", reloaded, ok)
	}
	if reloaded.Revision != 1 {
		t.Fatalf("revision = %d, want 1", reloaded.Revision)
	}
	if PersistReconciledTurnState(aiHome, reconciled) {
		t.Fatal("second persist should be ignored once snapshot is no longer working")
	}

	next := NewStateStore(StateStoreOptions{AIHomeDir: aiHome})
	if nextRes := next.Apply(StateEvent{
		Session: sess, EventID: "ev-next", Type: "session:turn-started", EventName: "UserPromptSubmit", At: 5000,
	}); !nextRes.Accepted {
		t.Fatalf("next turn-started failed: %+v", nextRes)
	}
	if PersistReconciledTurnState(aiHome, reconciled) {
		t.Fatal("stale reconciled snapshot must not overwrite a newer turn")
	}
}

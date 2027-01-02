package webuisessionhookapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

func TestLaunchTokenNotHijackedByInternalChildThreads(t *testing.T) {
	aiHome := t.TempDir()
	psDir := filepath.Join(aiHome, "run", "persistent-sessions")
	if err := os.MkdirAll(psDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const token = "8d3b0e811d40d3eb0e51c14c1bba8b12"
	nowRFC := time.Now().UTC().Format(time.RFC3339Nano)
	doc := map[string]any{
		"provider": "codex", "socket": "sock1", "session": "sess1",
		"created_at": nowRFC, "updated_at": nowRFC,
		"gateway": true, "runtime_scope": "gateway",
		"launch_token": token, "native_id": "main-thread-1", "native_id_source": "hook",
		"cwd": "/Users/dev/proj",
	}
	raw, _ := json.Marshal(doc)
	psPath := filepath.Join(psDir, "sock1--sess1.json")
	if err := os.WriteFile(psPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	bus := sessionevents.NewBus(sessionevents.BusOptions{})
	defer bus.Close()
	store := sessionevents.NewStateStore(sessionevents.StateStoreOptions{AIHomeDir: aiHome})
	handler, err := NewHandler(Dependencies{
		Authorizer: stubAuth{allow: true}, Bus: bus, StateStore: store, AIHomeDir: aiHome,
	})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := persistent.NewRegistry(filepath.Join(aiHome, "run"))
	if err != nil {
		t.Fatal(err)
	}
	readNativeID := func() string {
		t.Helper()
		entry, found, err := reg.Get(t.Context(), "sock1", "sess1")
		if err != nil || !found {
			t.Fatalf("registry.Get failed found=%v err=%v", found, err)
		}
		return entry.NativeID
	}
	post := func(body string) {
		t.Helper()
		rec := doHookPost(handler, Path, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("hook failed code=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	// 1. Codex 内部记忆线程在 ~/.codex/memories 继承同一 launchToken 触发 SessionStart/UserPromptSubmit。
	post(fmt.Sprintf(`{"provider":"codex","eventName":"SessionStart","sessionId":"mem-thread-99","launchToken":"%s","projectPath":"/Users/dev/.codex/memories","payload":{"session_id":"mem-thread-99","cwd":"/Users/dev/.codex/memories"}}`, token))
	if got := readNativeID(); got != "main-thread-1" {
		t.Fatalf("memory thread SessionStart hijacked native_id: got %s", got)
	}
	post(fmt.Sprintf(`{"provider":"codex","eventName":"UserPromptSubmit","sessionId":"mem-thread-99","launchToken":"%s","projectPath":"/Users/dev/.codex/memories","payload":{"session_id":"mem-thread-99","cwd":"/Users/dev/.codex/memories"}}`, token))
	if got := readNativeID(); got != "main-thread-1" {
		t.Fatalf("memory thread UserPromptSubmit hijacked native_id: got %s", got)
	}

	// 2. 子代理 PreToolUse 带 agent_id 和子 session_id，不得覆盖主会话绑定。
	post(fmt.Sprintf(`{"provider":"codex","eventName":"PreToolUse","sessionId":"subagent-thread","launchToken":"%s","projectPath":"/Users/dev/proj","payload":{"session_id":"subagent-thread","cwd":"/Users/dev/proj","agent_id":"agent-7"}}`, token))
	if got := readNativeID(); got != "main-thread-1" {
		t.Fatalf("subagent tool hook hijacked native_id: got %s", got)
	}

	// 3. 非身份建立事件即使不带 agent_id 也不应改写已有绑定。
	post(fmt.Sprintf(`{"provider":"codex","eventName":"PostToolUse","sessionId":"tool-child-thread","launchToken":"%s","projectPath":"/Users/dev/proj","payload":{"session_id":"tool-child-thread","cwd":"/Users/dev/proj"}}`, token))
	if got := readNativeID(); got != "main-thread-1" {
		t.Fatalf("non-identity tool hook hijacked native_id: got %s", got)
	}

	// 4. 真正的同目录 /resume 或 /clear（SessionStart/UserPromptSubmit 且 cwd 相同）允许正常切换。
	post(fmt.Sprintf(`{"provider":"codex","eventName":"UserPromptSubmit","sessionId":"main-thread-2","launchToken":"%s","projectPath":"/Users/dev/proj","payload":{"session_id":"main-thread-2","cwd":"/Users/dev/proj"}}`, token))
	if got := readNativeID(); got != "main-thread-2" {
		t.Fatalf("legitimate same-cwd resume must rebind native_id, got %s", got)
	}
}

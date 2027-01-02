package sessionread

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const codebuddyStateTestSID = "01a2c9f4-bbe8-7e87-b90d-b443a635a70f"

func writeCodebuddyStateLog(t *testing.T, hostHome, dirName, fileName string, lines []string, modTime time.Time) {
	t.Helper()
	logDir := filepath.Join(hostHome, dirName, "logs", "2026-12-31")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir log dir: %v", err)
	}
	path := filepath.Join(logDir, fileName)
	content := ""
	for _, line := range lines {
		content += line + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatalf("chtimes log: %v", err)
		}
	}
}

func TestReadCodebuddyRunStateParsesLatestTransition(t *testing.T) {
	hostHome := t.TempDir()
	writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.log", []string{
		`[12/31/2026, 3:18:38 PM.214] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=MODEL_REQUEST_STARTED | from=agent_running | to=model_requesting | lifecycle=running | busy=true | queueBusy=true`,
		`[12/31/2026, 3:18:39 PM.255] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=MODEL_STREAM_STARTED | from=model_requesting | to=model_streaming | lifecycle=running | busy=true | queueBusy=true | streamingToolName=Bash`,
		`[12/31/2026, 3:18:40 PM.001] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=01a20000-0000-7000-8000-000000000000 | event=MODEL_STREAM_STARTED | from=model_requesting | to=model_streaming | lifecycle=running | busy=true`,
	}, time.Time{})
	state, ok := readCodebuddyRunState(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID)
	if !ok {
		t.Fatal("expected live run state")
	}
	if state.State != "model_streaming" {
		t.Fatalf("state = %q, want model_streaming", state.State)
	}
	wantSince := time.Date(2026, 12, 31, 15, 18, 39, 255_000_000, time.Local)
	if !state.Since.Equal(wantSince) {
		t.Fatalf("since = %v, want %v", state.Since, wantSince)
	}
}

func TestReadCodebuddyRunStateSkipsStaleAndRotatedLogs(t *testing.T) {
	line := `[12/31/2026, 3:18:39 PM.255] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=MODEL_STREAM_STARTED | from=model_requesting | to=model_streaming | lifecycle=running | busy=true`
	hostHome := t.TempDir()
	writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.old.log", []string{line}, time.Time{})
	if _, ok := readCodebuddyRunState(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID); ok {
		t.Fatal("rotated .old.log must not be used for live state")
	}
	writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.log", []string{line}, time.Now().Add(-2*time.Hour))
	if _, ok := readCodebuddyRunState(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID); ok {
		t.Fatal("stale log must not be used for live state")
	}
}

func writeCodebuddyTranscript(t *testing.T, hostHome, projectDirName, content string) {
	t.Helper()
	dir := filepath.Join(hostHome, ".codebuddy", "projects", projectDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, codebuddyStateTestSID+".jsonl"), []byte(content), 0o644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
}

func TestReadActivityCodebuddyLiveStateOverridesGenericThinking(t *testing.T) {
	const projectDir = "Users-model-proj"
	userLine := `{"type":"message","role":"user","content":"hello","timestamp":1700000000000}`
	cases := []struct {
		state    string
		wantKind string
		wantText string
	}{
		{"preparing", "waiting", "准备请求"},
		{"pending", "waiting", "等待调度"},
		{"agent_running", "waiting", "准备推理"},
		{"model_requesting", "waiting", "等待模型响应"},
		{"model_streaming", "streaming", "模型输出中"},
	}
	for _, tc := range cases {
		t.Run(tc.state, func(t *testing.T) {
			hostHome := t.TempDir()
			writeCodebuddyTranscript(t, hostHome, projectDir, userLine+"\n")
			writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.log", []string{
				`[12/31/2026, 3:18:39 PM.255] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=TICK | from=agent_running | to=` + tc.state + ` | lifecycle=running | busy=true`,
			}, time.Time{})
			got := ReadActivity(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID, projectDir)
			if !got.Active || got.Kind != tc.wantKind || got.Text != tc.wantText {
				t.Fatalf("activity = %+v, want active %s %q", got, tc.wantKind, tc.wantText)
			}
			wantSince := time.Date(2026, 12, 31, 15, 18, 39, 255_000_000, time.Local)
			if !got.Since.Equal(wantSince) {
				t.Fatalf("since = %v, want %v", got.Since, wantSince)
			}
		})
	}
}

func TestReadActivityCodebuddyReasoningTextWinsOverLiveState(t *testing.T) {
	const projectDir = "Users-model-proj"
	hostHome := t.TempDir()
	transcript := `{"type":"message","role":"user","content":"hello","timestamp":1700000000000}` + "\n" +
		`{"type":"reasoning","timestamp":1700000001000,"content":[],"rawContent":[{"type":"reasoning_text","text":"Inspect the repository layout"}]}` + "\n" +
		`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"command\":\"ls\"}"}` + "\n" +
		`{"type":"function_call_result","timestamp":1700000002500,"callId":"c1","status":"success"}` + "\n"
	writeCodebuddyTranscript(t, hostHome, projectDir, transcript)
	writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.log", []string{
		`[12/31/2026, 3:18:39 PM.255] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=MODEL_STREAM_STARTED | from=model_requesting | to=model_streaming | lifecycle=running | busy=true`,
	}, time.Time{})
	got := ReadActivity(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID, projectDir)
	if !got.Active || got.Kind != "reasoning" || got.Text != "Inspect the repository layout" {
		t.Fatalf("activity = %+v, want latest reasoning text over generic live streaming label", got)
	}
}

func TestReadActivityCodebuddyToolWinsOverLiveState(t *testing.T) {
	const projectDir = "Users-model-proj"
	hostHome := t.TempDir()
	transcript := `{"type":"message","role":"user","content":"hello","timestamp":1700000000000}` + "\n" +
		`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"description\":\"List project files\",\"command\":\"ls -la\"}"}` + "\n"
	writeCodebuddyTranscript(t, hostHome, projectDir, transcript)
	writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.log", []string{
		`[12/31/2026, 3:18:39 PM.255] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=MODEL_STREAM_STARTED | from=model_requesting | to=model_streaming | lifecycle=running | busy=true`,
	}, time.Time{})
	got := ReadActivity(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID, projectDir)
	if !got.Active || got.Kind != "tool" || got.Text != "Bash · List project files" {
		t.Fatalf("activity = %+v, want running tool from transcript", got)
	}
}

func TestReadActivityCodebuddyLocalCommandSessionHasNoActivity(t *testing.T) {
	const projectDir = "Users-model-proj"
	hostHome := t.TempDir()
	transcript := `{"type":"message","role":"user","content":[{"type":"input_text","text":"<system-reminder data-role=\"command-caveat\">Caveat: The messages below were generated by the user while running local commands.</system-reminder>"}],"providerData":{"skipRun":true},"timestamp":1700000000000}` + "\n" +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"<local-command-stdout>change session 01a2c9f4-bbe8-7e87-b90d-b443a635a70f</local-command-stdout>"}],"providerData":{"skipRun":true},"timestamp":1700000004000}` + "\n"
	writeCodebuddyTranscript(t, hostHome, projectDir, transcript)
	writeCodebuddyStateLog(t, hostHome, ".codebuddy", "ai_home__proj.log", []string{
		`[12/31/2026, 3:24:44 PM.316] [Info] [pid=16773] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=SESSION_START | from=idle | to=idle | lifecycle=idle | busy=false`,
	}, time.Time{})
	got := ReadActivity(context.Background(), Options{HostHomeDir: hostHome}, "codebuddy", codebuddyStateTestSID, projectDir)
	if got.Active {
		t.Fatalf("activity = %+v, want inactive for local slash command session", got)
	}
}

func TestReadActivityCodebuddyStateFromFamilyLogDir(t *testing.T) {
	const projectDir = "Users-model-proj"
	hostHome := t.TempDir()
	writeCodebuddyTranscript(t, hostHome, projectDir, `{"type":"message","role":"user","content":"hi","timestamp":1700000000000}`+"\n")
	if err := os.MkdirAll(filepath.Join(hostHome, ".codebuddy-cn", "projects"), 0o755); err != nil {
		t.Fatalf("mkdir cn projects: %v", err)
	}
	writeCodebuddyStateLog(t, hostHome, ".codebuddy-cn", "ai_home__proj.log", []string{
		`[12/31/2026, 3:18:39 PM.255] [Info] [pid=4129] [SessionRunStateMachine] transition | sessionId=` + codebuddyStateTestSID + ` | event=TICK | from=agent_running | to=compacting | lifecycle=compacting | busy=true`,
	}, time.Time{})
	got := ReadActivity(context.Background(), Options{HostHomeDir: hostHome}, "codebuddycn", codebuddyStateTestSID, projectDir)
	if !got.Active || got.Kind != "compacting" || got.Text != "压缩上下文中" {
		t.Fatalf("activity = %+v, want compacting state from .codebuddy-cn logs", got)
	}
}

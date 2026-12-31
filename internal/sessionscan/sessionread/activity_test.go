package sessionread

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func activityTestLines(records ...string) [][]byte {
	out := make([][]byte, 0, len(records))
	for _, record := range records {
		if trimmed := strings.TrimSpace(record); trimmed != "" {
			out = append(out, []byte(trimmed))
		}
	}
	return out
}

func TestScanAgyActivityUsesNewestRecordOnly(t *testing.T) {
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name       string
		lines      [][]byte
		wantActive bool
		wantText   string
		wantSince  time.Time
		wantOK     bool
	}{
		{
			name: "running background task",
			lines: activityTestLines(
				`{"type":"USER_INPUT","content":"<USER_REQUEST>run</USER_REQUEST>","created_at":"2026-01-02T03:00:00.000Z"}`,
				`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"Running command\nTask Description: find foo bar\n"}`,
			),
			wantActive: true,
			wantText:   "后台任务 · find foo bar",
			wantSince:  since,
			wantOK:     true,
		},
		{
			name: "running without description",
			lines: activityTestLines(
				`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"still going"}`,
			),
			wantActive: true,
			wantText:   "后台任务",
			wantSince:  since,
			wantOK:     true,
		},
		{
			name: "completed record after older running task ends activity",
			lines: activityTestLines(
				`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"Task Description: find foo bar"}`,
				`{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-02T03:05:00.000Z","content":"done"}`,
			),
			wantOK: true,
		},
		{
			name: "malformed newest line is skipped",
			lines: activityTestLines(
				`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"Task Description: find foo bar"}`,
				`not-json`,
			),
			wantActive: true,
			wantText:   "后台任务 · find foo bar",
			wantSince:  since,
			wantOK:     true,
		},
		{
			name:   "empty tail is undecided",
			lines:  nil,
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, decided := scanAgyActivity(tc.lines)
			if decided != tc.wantOK {
				t.Fatalf("decided = %v, want %v (activity=%+v)", decided, tc.wantOK, got)
			}
			if got.Active != tc.wantActive || got.Text != tc.wantText {
				t.Fatalf("activity = %+v, want active=%v text=%q", got, tc.wantActive, tc.wantText)
			}
			if tc.wantActive && !got.Since.Equal(tc.wantSince) {
				t.Fatalf("since = %v, want %v", got.Since, tc.wantSince)
			}
		})
	}
}

func TestScanCodebuddyActivityMatrix(t *testing.T) {
	const (
		userRecord     = `{"type":"message","role":"user","content":"hello","timestamp":1700000000000}`
		reasoningRec   = `{"type":"reasoning","timestamp":1700000001000,"content":"thinking"}`
		assistantRec   = `{"type":"message","role":"assistant","content":"hi","timestamp":1700000009000}`
		turnMetricsRec = `{"type":"turn-metrics","timestamp":1700000009000,"durationMs":1000}`
	)
	cases := []struct {
		name       string
		lines      [][]byte
		wantActive bool
		wantKind   string
		wantText   string
		wantSince  time.Time
		wantOK     bool
	}{
		{
			name: "running tool uses description from arguments string",
			lines: activityTestLines(
				userRecord,
				reasoningRec,
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"description\":\"List project files\",\"command\":\"ls -la\"}"}`,
			),
			wantActive: true,
			wantKind:   "tool",
			wantText:   "Bash · List project files",
			wantSince:  time.UnixMilli(1700000002000),
			wantOK:     true,
		},
		{
			name: "completed tool falls back to thinking",
			lines: activityTestLines(
				userRecord,
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"command\":\"ls\"}"}`,
				`{"type":"function_call_result","timestamp":1700000002500,"callId":"c1","status":"success"}`,
			),
			wantActive: true,
			wantKind:   "thinking",
			wantText:   "思考中",
			wantSince:  time.UnixMilli(1700000002500),
			wantOK:     true,
		},
		{
			name: "parallel calls keep the still running one",
			lines: activityTestLines(
				userRecord,
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Read","arguments":"{\"file_path\":\"/tmp/a.go\"}"}`,
				`{"type":"function_call","timestamp":1700000002100,"callId":"c2","name":"Bash","arguments":"{\"command\":\"pwd\"}"}`,
				`{"type":"function_call_result","timestamp":1700000002200,"callId":"c2","status":"success"}`,
			),
			wantActive: true,
			wantKind:   "tool",
			wantText:   "Read · /tmp/a.go",
			wantSince:  time.UnixMilli(1700000002000),
			wantOK:     true,
		},
		{
			name: "turn metrics ends the turn",
			lines: activityTestLines(
				userRecord,
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"command\":\"ls\"}"}`,
				`{"type":"function_call_result","timestamp":1700000002500,"callId":"c1","status":"success"}`,
				turnMetricsRec,
			),
			wantOK: true,
		},
		{
			name: "assistant message ends the turn",
			lines: activityTestLines(
				userRecord,
				assistantRec,
			),
			wantOK: true,
		},
		{
			name: "user prompt waiting for model is thinking",
			lines: activityTestLines(
				userRecord,
				`{"type":"message","role":"user","content":"second","timestamp":1700000003000}`,
			),
			wantActive: true,
			wantKind:   "thinking",
			wantText:   "思考中",
			wantSince:  time.UnixMilli(1700000003000),
			wantOK:     true,
		},
		{
			name: "local slash command session with skipRun messages is not activity",
			lines: activityTestLines(
				`{"type":"message","role":"user","content":[{"type":"input_text","text":"<system-reminder data-role=\"command-caveat\">Caveat: The messages below were generated by the user while running local commands.</system-reminder>"}],"providerData":{"skipRun":true},"timestamp":1700000000000}`,
				`{"type":"message","role":"user","content":[{"type":"input_text","text":"<local-command-stdout>change session 01a2c9f4-bbe8-7e87-b90d-b443a635a70f</local-command-stdout>"}],"providerData":{"skipRun":true},"timestamp":1700000004000}`,
			),
			wantOK: false,
		},
		{
			name: "local command wrapper without skipRun is not activity",
			lines: activityTestLines(
				`{"type":"message","role":"user","content":"<local-command-stdout>change session 01a2c9f4-bbe8-7e87-b90d-b443a635a70f</local-command-stdout>","timestamp":1700000004000}`,
			),
			wantOK: false,
		},
		{
			name: "real prompt after local command messages is still thinking",
			lines: activityTestLines(
				`{"type":"message","role":"user","content":[{"type":"input_text","text":"<system-reminder data-role=\"command-caveat\">Caveat: local commands</system-reminder>"}],"providerData":{"skipRun":true},"timestamp":1700000001000}`,
				`{"type":"message","role":"user","content":[{"type":"input_text","text":"<command-name>/goal</command-name>"}],"providerData":{"skipRun":true},"timestamp":1700000002000}`,
				`{"type":"message","role":"user","content":"fix the title","timestamp":1700000005000}`,
			),
			wantActive: true,
			wantKind:   "thinking",
			wantText:   "思考中",
			wantSince:  time.UnixMilli(1700000005000),
			wantOK:     true,
		},
		{
			name: "local command messages after an assistant reply end the turn",
			lines: activityTestLines(
				`{"type":"message","role":"assistant","content":"done","timestamp":1700000001000}`,
				`{"type":"message","role":"user","content":[{"type":"input_text","text":"<local-command-stdout>change session x</local-command-stdout>"}],"providerData":{"skipRun":true},"timestamp":1700000004000}`,
			),
			wantOK: true,
		},
		{
			name: "reasoning record is thinking",
			lines: activityTestLines(
				userRecord,
				reasoningRec,
			),
			wantActive: true,
			wantKind:   "thinking",
			wantText:   "思考中",
			wantSince:  time.UnixMilli(1700000001000),
			wantOK:     true,
		},
		{
			name: "reasoning record shows rawContent reasoning_text",
			lines: activityTestLines(
				userRecord,
				`{"type":"reasoning","timestamp":1700000001000,"content":[],"rawContent":[{"type":"reasoning_text","text":"  Checking the parser\n for the reasoning summary  "}]}`,
			),
			wantActive: true,
			wantKind:   "reasoning",
			wantText:   "Checking the parser for the reasoning summary",
			wantSince:  time.UnixMilli(1700000001000),
			wantOK:     true,
		},
		{
			name: "completed tool followed by reasoning shows reasoning summary since latest event",
			lines: activityTestLines(
				userRecord,
				`{"type":"reasoning","timestamp":1700000001000,"content":[],"rawContent":[{"type":"reasoning_text","text":"List the directory before editing"}]}`,
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"command\":\"ls\"}"}`,
				`{"type":"function_call_result","timestamp":1700000002500,"callId":"c1","status":"success"}`,
			),
			wantActive: true,
			wantKind:   "reasoning",
			wantText:   "List the directory before editing",
			wantSince:  time.UnixMilli(1700000002500),
			wantOK:     true,
		},
		{
			name: "reasoning record without text falls back to thinking",
			lines: activityTestLines(
				userRecord,
				`{"type":"reasoning","timestamp":1700000001000,"content":[],"rawContent":[{"type":"reasoning_text","text":"   "}]}`,
			),
			wantActive: true,
			wantKind:   "thinking",
			wantText:   "思考中",
			wantSince:  time.UnixMilli(1700000001000),
			wantOK:     true,
		},
		{
			name: "arguments object is also accepted",
			lines: activityTestLines(
				userRecord,
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Grep","arguments":{"pattern":"TODO"}}`,
			),
			wantActive: true,
			wantKind:   "tool",
			wantText:   "Grep · TODO",
			wantSince:  time.UnixMilli(1700000002000),
			wantOK:     true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, decided := scanCodebuddyActivity(tc.lines)
			if decided != tc.wantOK {
				t.Fatalf("decided = %v, want %v (activity=%+v)", decided, tc.wantOK, got)
			}
			if got.Active != tc.wantActive || got.Kind != tc.wantKind || got.Text != tc.wantText {
				t.Fatalf("activity = %+v, want active=%v kind=%q text=%q", got, tc.wantActive, tc.wantKind, tc.wantText)
			}
			if tc.wantActive && !got.Since.Equal(tc.wantSince) {
				t.Fatalf("since = %v, want %v", got.Since, tc.wantSince)
			}
		})
	}
}

func TestScanActivityLinesRoutesCodebuddyFamily(t *testing.T) {
	lines := activityTestLines(
		`{"type":"message","role":"user","content":"hello","timestamp":1000}`,
		`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"command\":\"ls\"}"}`,
	)
	for _, provider := range []string{"codebuddy", "codebuddycn", "workbuddy", "workbuddycn"} {
		got, decided := scanActivityLines(provider, lines)
		if !decided || !got.Active || got.Kind != "tool" || got.Text != "Bash · ls" || !got.Since.Equal(time.UnixMilli(1700000002000)) {
			t.Fatalf("provider %s: activity = %+v decided=%v", provider, got, decided)
		}
	}
}

func TestReadActivityAgyAndCodebuddyFamilyFiles(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	opts := Options{HostHomeDir: hostHome, AIHomeDir: filepath.Join(hostHome, ".ai_home")}

	agyPath := filepath.Join(hostHome, ".gemini", "antigravity", "brain", "agy-live", ".system_generated", "logs", "transcript.jsonl")
	writeTestFile(t, agyPath,
		`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"Task Description: find foo bar"}`+"\n")
	got := ReadActivity(ctx, opts, "agy", "agy-live", "")
	if !got.Active || got.Kind != "tool" || got.Text != "后台任务 · find foo bar" || !got.Since.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("agy running activity = %+v", got)
	}
	writeTestFile(t, agyPath,
		`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"Task Description: find foo bar"}`+"\n"+
			`{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-02T03:05:00.000Z","content":"done"}`+"\n")
	if got := ReadActivity(ctx, opts, "agy", "agy-live", ""); got.Active {
		t.Fatalf("agy completed activity should be empty, got %+v", got)
	}

	family := []struct {
		provider string
		dir      string
	}{
		{"codebuddy", ".codebuddy"},
		{"codebuddycn", ".codebuddy-cn"},
		{"workbuddy", ".workbuddy-ai"},
		{"workbuddycn", ".workbuddy"},
	}
	for _, tc := range family {
		sid := "sess-" + tc.provider
		writeTestFile(t, filepath.Join(hostHome, tc.dir, "projects", "proj-1", sid+".jsonl"),
			`{"type":"message","role":"user","content":"hello","timestamp":1000}`+"\n"+
				`{"type":"function_call","timestamp":1700000002000,"callId":"c1","name":"Bash","arguments":"{\"description\":\"List files\",\"command\":\"ls\"}"}`+"\n")
		got := ReadActivity(ctx, opts, tc.provider, sid, "")
		if !got.Active || got.Kind != "tool" || got.Text != "Bash · List files" || !got.Since.Equal(time.UnixMilli(1700000002000)) {
			t.Fatalf("provider %s activity = %+v", tc.provider, got)
		}
	}

	if got := ReadActivity(ctx, opts, "gemini", "agy-live", ""); got.Active {
		t.Fatalf("unsupported provider should stay empty, got %+v", got)
	}
}

func TestWorkingFallbackActivityMatrix(t *testing.T) {
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		provider  string
		turnState string
		want      bool
	}{
		{"agy", "working", false},
		{"AGY", "Working", false},
		{"codebuddy", "working", true},
		{"codebuddycn", "working", true},
		{"workbuddy", "working", true},
		{"workbuddycn", "working", true},
		{"agy", "completed", false},
		{"agy", "idle", false},
		{"codebuddy", "completed", false},
		{"claude", "working", false},
		{"codex", "working", false},
		{"agy", "", false},
	}
	for _, tc := range cases {
		got := WorkingFallbackActivity(tc.provider, tc.turnState, since)
		if got.Active != tc.want {
			t.Fatalf("%s/%s active = %v, want %v (%+v)", tc.provider, tc.turnState, got.Active, tc.want, got)
		}
		if tc.want {
			if got.Kind != "thinking" || got.Text != "思考中" || !got.Since.Equal(since) {
				t.Fatalf("%s/%s fallback = %+v", tc.provider, tc.turnState, got)
			}
		}
	}
}

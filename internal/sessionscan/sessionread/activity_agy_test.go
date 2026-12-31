package sessionread

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func agyTestVarint(value uint64) []byte {
	var out []byte
	for value >= 0x80 {
		out = append(out, byte(value)|0x80)
		value >>= 7
	}
	return append(out, byte(value))
}

func agyTestFieldVarint(num int, value uint64) []byte {
	return append(agyTestVarint(uint64(num)<<3), agyTestVarint(value)...)
}

func agyTestFieldBytes(num int, data []byte) []byte {
	out := agyTestVarint(uint64(num)<<3 | 2)
	out = append(out, agyTestVarint(uint64(len(data)))...)
	return append(out, data...)
}

func agyTestJoin(parts ...[]byte) []byte {
	var out []byte
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func agyTestTimestamp(sec int64, nanos uint32) []byte {
	return agyTestJoin(agyTestFieldVarint(1, uint64(sec)), agyTestFieldVarint(2, uint64(nanos)))
}

func agyTestToolCall(callID, name, args string) []byte {
	return agyTestJoin(
		agyTestFieldBytes(1, []byte(callID)),
		agyTestFieldBytes(2, []byte(name)),
		agyTestFieldBytes(3, []byte(args)),
	)
}

func TestScanAgyLiveStepMatrix(t *testing.T) {
	const startSec = int64(1798700440)
	const startNanos = uint32(974602000)
	since := time.Unix(startSec, int64(startNanos))

	cases := []struct {
		name       string
		payload    []byte
		wantActive bool
		wantKind   string
		wantText   string
		wantSince  time.Time
	}{
		{
			name: "generating planner shows live thinking summary",
			payload: agyTestJoin(
				agyTestFieldVarint(1, agyStepTypePlannerResponse),
				agyTestFieldVarint(4, agyStepStatusGenerating),
				agyTestFieldBytes(5, agyTestFieldBytes(1, agyTestTimestamp(startSec, startNanos))),
				agyTestFieldBytes(20, agyTestFieldBytes(3, []byte("Cross-referencing recent session owners reveals a bug report.\n\n"))),
			),
			wantActive: true,
			wantKind:   "reasoning",
			wantText:   "Cross-referencing recent session owners reveals a bug report.",
			wantSince:  since,
		},
		{
			name: "generating planner falls back to emitted tool call",
			payload: agyTestJoin(
				agyTestFieldVarint(1, agyStepTypePlannerResponse),
				agyTestFieldVarint(4, agyStepStatusGenerating),
				agyTestFieldBytes(5, agyTestFieldBytes(1, agyTestTimestamp(startSec, startNanos))),
				agyTestFieldBytes(20, agyTestFieldBytes(7, agyTestToolCall("call_1", "run_command", `{"CommandLine":"ls -la","toolSummary":"List project files"}`))),
			),
			wantActive: true,
			wantKind:   "tool",
			wantText:   "run_command · List project files",
			wantSince:  since,
		},
		{
			name: "running tool step shows tool with path",
			payload: agyTestJoin(
				agyTestFieldVarint(1, 132),
				agyTestFieldVarint(4, agyStepStatusRunning),
				agyTestFieldBytes(5, agyTestJoin(
					agyTestFieldBytes(1, agyTestTimestamp(startSec, startNanos)),
					agyTestFieldBytes(4, agyTestToolCall("call_2", "read_file", `{"Path":"/tmp/a.go"}`)),
				)),
			),
			wantActive: true,
			wantKind:   "tool",
			wantText:   "read_file · /tmp/a.go",
			wantSince:  since,
		},
		{
			name: "done planner is not active",
			payload: agyTestJoin(
				agyTestFieldVarint(1, agyStepTypePlannerResponse),
				agyTestFieldVarint(4, 3),
				agyTestFieldBytes(5, agyTestFieldBytes(1, agyTestTimestamp(startSec, startNanos))),
				agyTestFieldBytes(20, agyTestFieldBytes(3, []byte("finished thinking"))),
			),
		},
		{
			name: "generating planner without text is not active",
			payload: agyTestJoin(
				agyTestFieldVarint(1, agyStepTypePlannerResponse),
				agyTestFieldVarint(4, agyStepStatusGenerating),
				agyTestFieldBytes(5, agyTestFieldBytes(1, agyTestTimestamp(startSec, startNanos))),
			),
		},
		{
			name:    "truncated payload is ignored",
			payload: agyTestJoin(agyTestFieldVarint(1, agyStepTypePlannerResponse), agyTestFieldVarint(4, agyStepStatusGenerating), []byte{0x2a, 0x80}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scanAgyLiveStep(tc.payload)
			if got.Active != tc.wantActive || got.Kind != tc.wantKind || got.Text != tc.wantText {
				t.Fatalf("activity = %+v, want active=%v kind=%q text=%q", got, tc.wantActive, tc.wantKind, tc.wantText)
			}
			if tc.wantActive && !got.Since.Equal(tc.wantSince) {
				t.Fatalf("since = %v, want %v", got.Since, tc.wantSince)
			}
		})
	}
}

func TestReadActivityAgyLiveConversationDB(t *testing.T) {
	ctx := context.Background()
	hostHome := t.TempDir()
	opts := Options{HostHomeDir: hostHome, AIHomeDir: filepath.Join(hostHome, ".ai_home")}

	const sid = "agy-live"
	dbPath := filepath.Join(hostHome, ".gemini", "antigravity-cli", "conversations", sid+".db")
	createTestSQLiteDB(t, dbPath, `CREATE TABLE steps (idx integer, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, step_payload blob, PRIMARY KEY (idx))`, nil)

	startSec := int64(1798700440)
	thinkingPayload := agyTestJoin(
		agyTestFieldVarint(1, agyStepTypePlannerResponse),
		agyTestFieldVarint(4, agyStepStatusGenerating),
		agyTestFieldBytes(5, agyTestFieldBytes(1, agyTestTimestamp(startSec, 0))),
		agyTestFieldBytes(20, agyTestFieldBytes(3, []byte("Inspecting the live step payload"))),
	)
	execPayload := agyTestJoin(
		agyTestFieldVarint(1, 132),
		agyTestFieldVarint(4, agyStepStatusRunning),
		agyTestFieldBytes(5, agyTestJoin(
			agyTestFieldBytes(1, agyTestTimestamp(startSec, 0)),
			agyTestFieldBytes(4, agyTestToolCall("call_1", "run_command", `{"CommandLine":"ls","toolSummary":"List project files"}`)),
		)),
	)

	writeStep := func(idx int, stepType, status int, payload []byte) {
		t.Helper()
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer db.Close()
		if _, err := db.Exec(`INSERT OR REPLACE INTO steps(idx, step_type, status, step_payload) VALUES (?, ?, ?, ?)`, idx, stepType, status, payload); err != nil {
			t.Fatalf("insert step: %v", err)
		}
	}

	writeStep(1, agyStepTypePlannerResponse, 3, nil)
	writeStep(2, agyStepTypePlannerResponse, agyStepStatusGenerating, thinkingPayload)
	got := ReadActivity(ctx, opts, "agy", sid, "")
	if !got.Active || got.Kind != "reasoning" || got.Text != "Inspecting the live step payload" || !got.Since.Equal(time.Unix(startSec, 0)) {
		t.Fatalf("live thinking activity = %+v", got)
	}

	writeStep(3, 132, agyStepStatusRunning, execPayload)
	got = ReadActivity(ctx, opts, "agy", sid, "")
	if !got.Active || got.Kind != "tool" || got.Text != "run_command · List project files" {
		t.Fatalf("live tool activity = %+v", got)
	}

	// Once the newest step is done and the transcript has no running task,
	// AGY reports no activity (no generic placeholder).
	writeStep(4, agyStepTypePlannerResponse, 3, nil)
	if got := ReadActivity(ctx, opts, "agy", sid, ""); got.Active {
		t.Fatalf("completed agy session should be inactive, got %+v", got)
	}
	if got := WorkingFallbackActivity("agy", "working", time.Unix(startSec, 0)); got.Active {
		t.Fatalf("agy working must not fall back to a generic placeholder, got %+v", got)
	}

	// With no live step, the transcript still surfaces a latest RUNNING
	// background task record.
	transcriptPath := filepath.Join(hostHome, ".gemini", "antigravity", "brain", sid, ".system_generated", "logs", "transcript.jsonl")
	writeTestFile(t, transcriptPath,
		`{"type":"SYSTEM_MESSAGE","status":"RUNNING","created_at":"2026-01-02T03:04:05.000Z","content":"Task Description: find foo bar"}`+"\n")
	got = ReadActivity(ctx, opts, "agy", sid, "")
	if !got.Active || got.Kind != "tool" || got.Text != "后台任务 · find foo bar" {
		t.Fatalf("transcript background task activity = %+v", got)
	}
}

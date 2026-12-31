package sessionread

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

// Cortex step_type / step status values stored in AGY's conversations/<sid>.db
// (CortexStepStatus enum: 2=RUNNING, 3=DONE, 8=GENERATING).
const (
	agyStepTypePlannerResponse = 15
	agyStepStatusRunning       = 2
	agyStepStatusGenerating    = 8
)

// readAgyLiveActivity reads the in-flight AGY step from the per-session
// conversation DB. Unlike the brain transcript (which only gains a record when
// a step finishes), the steps table is updated while the model streams its
// thinking summary or a tool executes, so it carries the live activity text.
func readAgyLiveActivity(ctx context.Context, opts Options, sessionID string) Activity {
	hostHome := strings.TrimSpace(opts.HostHomeDir)
	if hostHome == "" {
		return Activity{}
	}
	for _, root := range agyConversationRoots(hostHome) {
		dbPath := filepath.Join(root, sessionID+".db")
		if !fileExistsRegular(dbPath) {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		activity := readAgyLiveActivityFromDB(readCtx, dbPath)
		cancel()
		return activity
	}
	return Activity{}
}

func agyConversationRoots(home string) []string {
	return []string{
		filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity-cli", "conversations"),
		filepath.Join(home, providerroot.ConfigDir("agy"), "antigravity", "conversations"),
	}
}

func readAgyLiveActivityFromDB(ctx context.Context, dbPath string) Activity {
	db, ok, err := openReadOnlySQLite(ctx, dbPath)
	if err != nil || !ok {
		return Activity{}
	}
	defer db.Close()
	var payload []byte
	if err := db.QueryRowContext(ctx, `SELECT step_payload FROM steps ORDER BY idx DESC LIMIT 1`).Scan(&payload); err != nil {
		return Activity{}
	}
	return scanAgyLiveStep(payload)
}

// scanAgyLiveStep decodes the newest step's protobuf payload and returns its
// activity only while the step is still running.
func scanAgyLiveStep(payload []byte) Activity {
	top := agyProtoFields(payload)
	stepType, _ := agyProtoVarint(top, 1)
	status, ok := agyProtoVarint(top, 4)
	if !ok || (status != agyStepStatusRunning && status != agyStepStatusGenerating) {
		return Activity{}
	}
	meta := agyProtoFields(agyProtoBytes(top, 5))
	since := agyProtoTimestamp(agyProtoBytes(meta, 1))
	if stepType == agyStepTypePlannerResponse {
		out := agyProtoFields(agyProtoBytes(top, 20))
		if thinking := collapseActivityText(string(agyProtoBytes(out, 3))); thinking != "" {
			return Activity{Active: true, Kind: "reasoning", Text: thinking, Since: since}
		}
		calls := agyProtoAllBytes(out, 7)
		for i := len(calls) - 1; i >= 0; i-- {
			if activity := agyToolCallActivity(calls[i], since); activity.Active {
				return activity
			}
		}
		return Activity{}
	}
	if call := agyProtoBytes(meta, 4); len(call) > 0 {
		return agyToolCallActivity(call, since)
	}
	return Activity{}
}

// agyToolCallActivity renders a Cortex tool call message: field 2 is the tool
// name, field 3 the JSON arguments.
func agyToolCallActivity(call []byte, since time.Time) Activity {
	fields := agyProtoFields(call)
	name := strings.TrimSpace(string(agyProtoBytes(fields, 2)))
	if name == "" {
		return Activity{}
	}
	text := name
	if detail := agyToolDetail(agyProtoBytes(fields, 3)); detail != "" {
		text = name + " · " + detail
	}
	return Activity{Active: true, Kind: "tool", Text: truncateActivityText(text), Since: since}
}

// agyToolDetail picks the human-facing argument of an AGY tool call
// (run_command carries toolSummary, read_file carries Path, ...).
func agyToolDetail(raw []byte) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return collapseActivityText(text)
		}
		return ""
	}
	keys := []string{
		"toolSummary", "Path", "Target", "TargetFile", "file_path", "filePath",
		"CommandLine", "command", "cmd", "Query", "query", "pattern", "url",
		"Prompt", "Recipient",
	}
	for _, key := range keys {
		if value := activityDetailValue(input[key]); value != "" {
			return collapseActivityText(value)
		}
	}
	return ""
}

type agyProtoField struct {
	num    int
	wire   int
	varint uint64
	bytes  []byte
}

// agyProtoFields decodes the top-level fields of a protobuf wire message,
// skipping fields we do not need and stopping safely on truncated input.
func agyProtoFields(raw []byte) []agyProtoField {
	fields := make([]agyProtoField, 0, 8)
	for i := 0; i < len(raw); {
		key, n := agyProtoVarintAt(raw[i:])
		if n == 0 {
			break
		}
		i += n
		field := agyProtoField{num: int(key >> 3), wire: int(key & 7)}
		if field.num <= 0 {
			break
		}
		switch field.wire {
		case 0:
			value, m := agyProtoVarintAt(raw[i:])
			if m == 0 {
				return fields
			}
			i += m
			field.varint = value
		case 1:
			if i+8 > len(raw) {
				return fields
			}
			i += 8
		case 2:
			length, m := agyProtoVarintAt(raw[i:])
			if m == 0 {
				return fields
			}
			i += m
			if length > uint64(len(raw)-i) {
				return fields
			}
			field.bytes = raw[i : i+int(length)]
			i += int(length)
		case 5:
			if i+4 > len(raw) {
				return fields
			}
			i += 4
		default:
			return fields
		}
		fields = append(fields, field)
	}
	return fields
}

func agyProtoVarintAt(raw []byte) (uint64, int) {
	var value uint64
	for i := 0; i < len(raw) && i < 10; i++ {
		b := raw[i]
		value |= uint64(b&0x7f) << (7 * uint(i))
		if b&0x80 == 0 {
			return value, i + 1
		}
	}
	return 0, 0
}

func agyProtoVarint(fields []agyProtoField, num int) (uint64, bool) {
	for _, field := range fields {
		if field.num == num && field.wire == 0 {
			return field.varint, true
		}
	}
	return 0, false
}

func agyProtoBytes(fields []agyProtoField, num int) []byte {
	for _, field := range fields {
		if field.num == num && field.wire == 2 {
			return field.bytes
		}
	}
	return nil
}

func agyProtoAllBytes(fields []agyProtoField, num int) [][]byte {
	var out [][]byte
	for _, field := range fields {
		if field.num == num && field.wire == 2 {
			out = append(out, field.bytes)
		}
	}
	return out
}

func agyProtoTimestamp(raw []byte) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	fields := agyProtoFields(raw)
	seconds, ok := agyProtoVarint(fields, 1)
	if !ok || seconds == 0 {
		return time.Time{}
	}
	nanos, _ := agyProtoVarint(fields, 2)
	return time.Unix(int64(seconds), int64(nanos))
}

package codexrollout

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

// HistoricalTurn is an immutable local submission window. Unlike an interactive
// history projection, a retrospective comparison cannot pick the latest model
// from several contexts, infer a missing turn, or follow a growing transcript.
type HistoricalTurn struct {
	ThreadID, TurnID, Cwd, Terminal string
	NotBefore, NotAfter             int64
}

func (t HistoricalTurn) ReadContext(ctx context.Context, file *os.File) (string, string, bool) {
	end := map[string]string{"turn.interrupted": "turn_aborted", "turn.completed": "task_complete"}[t.Terminal]
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > hardMaxBytes ||
		t.ThreadID == "" || t.TurnID == "" || t.Cwd == "" || end == "" || t.NotBefore <= 0 || t.NotAfter < t.NotBefore {
		return "", "", false
	}
	scan := bufio.NewScanner(io.NewSectionReader(file, 0, info.Size()))
	scan.Buffer(make([]byte, 4096), 1<<20)
	var header, started, closed bool
	var actual, effort string
	previous := t.NotBefore
	for scan.Scan() {
		var row struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
			} `json:"payload"`
		}
		if ctx.Err() != nil || json.Unmarshal(scan.Bytes(), &row) != nil || row.Type == "" {
			return "", "", false
		}
		if header && row.Type != "session_meta" && row.Type != "turn_context" && !(row.Type == "event_msg" &&
			(row.Payload.Type == "task_started" || row.Payload.Type == "task_complete" || row.Payload.Type == "turn_aborted")) {
			continue
		}
		record, err := jsondocument.Object(scan.Bytes())
		payload, _ := record["payload"].(map[string]any)
		if err != nil || record["type"] != row.Type || payload == nil {
			return "", "", false
		}
		if !header || row.Type == "session_meta" {
			if header || row.Type != "session_meta" || payload["id"] != t.ThreadID || payload["cwd"] != t.Cwd {
				return "", "", false
			}
			header = true
			continue
		}
		if payload["turn_id"] != t.TurnID {
			if started && !closed {
				return "", "", false
			}
			continue
		}
		stamp, _ := record["timestamp"].(string)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.UnixMilli() < previous || at.UnixMilli() > t.NotAfter || closed {
			return "", "", false
		}
		previous = at.UnixMilli()
		switch {
		case row.Type == "event_msg" && payload["type"] == "task_started" && !started:
			started = true
		case row.Type == "turn_context" && started && actual == "" && payload["cwd"] == t.Cwd:
			actual, _ = payload["model"].(string)
			effort, _ = payload["effort"].(string)
			if strings.TrimSpace(actual) == "" || strings.EqualFold(actual, "<synthetic>") || strings.TrimSpace(effort) == "" {
				return "", "", false
			}
		case row.Type == "event_msg" && payload["type"] == end && actual != "":
			closed = true
		default:
			return "", "", false
		}
	}
	after, err := file.Stat()
	if !closed || ctx.Err() != nil || scan.Err() != nil || err != nil || after.Size() != info.Size() || verifySnapshot(file.Name(), file, info) != nil {
		return "", "", false
	}
	return actual, effort, true
}

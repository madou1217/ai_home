package codexrollout

import (
	"bufio"
	"context"
	"io"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

// CompletedCommands compares evidence from closed native turns after a
// projection failure. Only the item ID and the record time leave the reader.
// A function_call, its output or even task_complete is not a command receipt.
func (t HistoricalTurn) CompletedCommands(ctx context.Context, file *os.File, model, effort string) map[string]int64 {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > stageSnapshotMaxBytes || t.Terminal != "turn.failed" ||
		t.ThreadID == "" || t.TurnID == "" || t.Cwd == "" || t.NotBefore <= 0 || t.NotAfter < t.NotBefore ||
		model == "" || strings.EqualFold(model, "<synthetic>") || effort == "" {
		return nil
	}
	scan := bufio.NewScanner(io.NewSectionReader(file, 0, info.Size()))
	scan.Buffer(make([]byte, 4096), 1<<20)
	var header, started, observed, closed bool
	previous := t.NotBefore
	commands := make(map[string]int64)
	for scan.Scan() {
		if ctx.Err() != nil {
			return nil
		}
		row, err := jsondocument.Object(scan.Bytes())
		kind, _ := row["type"].(string)
		payload, _ := row["payload"].(map[string]any)
		if err != nil || kind == "" || payload == nil {
			return nil
		}
		if !header || kind == "session_meta" {
			if header || kind != "session_meta" || payload["id"] != t.ThreadID || payload["cwd"] != t.Cwd || payload["history_mode"] != "paginated" {
				return nil
			}
			header = true
			continue
		}
		event, _ := payload["type"].(string)
		if kind != "turn_context" && !(kind == "event_msg" && (event == "task_started" || event == "task_complete" || event == "turn_aborted" || event == "item_completed")) {
			continue
		}
		if payload["turn_id"] != t.TurnID {
			if started && !closed {
				return nil
			}
			continue
		}
		stamp, _ := row["timestamp"].(string)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.UnixMilli() < previous || at.UnixMilli() > t.NotAfter || closed {
			return nil
		}
		previous = at.UnixMilli()
		if thread, present := payload["thread_id"]; present && thread != t.ThreadID {
			return nil
		}
		switch {
		case kind == "event_msg" && event == "task_started" && !started:
			started = true
		case kind == "turn_context" && started:
			// Compaction can repeat the context. Every observation must
			// independently agree with the already verified stage identity.
			if payload["cwd"] != t.Cwd || payload["model"] != model || payload["effort"] != effort {
				return nil
			}
			observed = true
		case kind == "event_msg" && event == "item_completed" && observed:
			item, _ := payload["item"].(map[string]any)
			itemType, _ := item["type"].(string)
			if payload["thread_id"] != t.ThreadID || itemType == "" {
				return nil
			}
			if itemType == "CommandExecution" {
				id, _ := item["id"].(string)
				if _, duplicate := commands[id]; duplicate || id == "" || strings.TrimSpace(id) != id || len(commands) >= maxTrackedTurns {
					return nil
				}
				commands[id] = previous
			}
		case kind == "event_msg" && event == "task_complete" && observed:
			closed = true
		default:
			return nil
		}
	}
	after, err := file.Stat()
	if !closed || ctx.Err() != nil || scan.Err() != nil || err != nil || after.Size() != info.Size() || verifySnapshot(file.Name(), file, info) != nil {
		return nil
	}
	return commands
}

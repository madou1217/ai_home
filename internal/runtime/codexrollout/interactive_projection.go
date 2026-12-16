package codexrollout

import (
	"crypto/sha256"
	"encoding/json"
)

// InteractiveClosure is a failure ledger, never a successful Do. It is only
// available for a fresh, single-thread turn with one fully closed terminal.
// Command start order can differ from the completion order used by RPC.
type InteractiveClosure struct {
	Terminal                       string
	TerminalStarted, TerminalEnded int64
	Writes, Nonzero                int
	Exits                          map[string]int64
	Starts, Items                  []string
	messages                       map[string][sha256.Size]byte
}

func (l *InteractiveClosure) MatchesMessage(id, text string) bool {
	h, ok := l.messages[id]
	return ok && text != "" && sha256.Sum256([]byte(text)) == h
}

// Track the extra constraints without changing which pre-existing non-tty
// ledgers can be inspected. Never retain command output or terminal input.
type interactiveTrace struct {
	InteractiveClosure
	unsupported bool
	answer      string
	delivered   int
}

func (l *interactiveTrace) call(id string, args map[string]any, poll bool, at int64) {
	for k, v := range args {
		switch {
		case k == "max_output_tokens" || k == "yield_time_ms":
			n, ok := v.(json.Number)
			i, err := n.Int64()
			if !ok || err != nil || i < 0 {
				l.unsupported = true
			}
		case poll && (k == "session_id" || k == "chars"):
		case !poll && (k == "cmd" || k == "workdir" || k == "login" || k == "tty"):
		default:
			l.unsupported = true
		}
	}
	if poll {
		return
	}
	l.Starts = append(l.Starts, id)
	if args["login"] != false {
		l.unsupported = true
	}
	if args["tty"] == true {
		if l.Terminal != "" {
			l.unsupported = true
		}
		l.Terminal, l.TerminalStarted = id, at
	}
}

func (l *interactiveTrace) item(event, item map[string]any, at int64) {
	id, _ := item["id"].(string)
	if l.answer != "" || (len(l.Items) == 0) != (item["type"] == "UserMessage") {
		l.unsupported = true
	}
	l.Items = append(l.Items, id)
	switch item["type"] {
	case "CommandExecution":
		if l.Terminal == id {
			// A late delivery is not proof the process was still running.
			// Use the native process interval, then require the same RPC times.
			start, _ := event["started_at_ms"].(json.Number)
			end, _ := event["completed_at_ms"].(json.Number)
			a, e1 := start.Int64()
			b, e2 := end.Int64()
			if e1 != nil || e2 != nil || a < l.TerminalStarted || b <= a || b > at {
				l.unsupported = true
			}
			l.TerminalStarted, l.TerminalEnded = a, b
		}
		argv, _ := item["command"].([]any)
		if len(argv) != 3 || argv[1] != "-c" {
			l.unsupported = true
		}
	case "Reasoning", "UserMessage":
	case "AgentMessage":
		parts, _ := item["content"].([]any)
		if len(parts) != 1 {
			l.unsupported = true
			return
		}
		part, _ := parts[0].(map[string]any)
		text, _ := part["text"].(string)
		if part["type"] != "Text" || len(part) != 2 || text == "" || len(l.messages) != l.delivered {
			l.unsupported = true
		}
		l.messages[id] = sha256.Sum256([]byte(text))
		if item["phase"] == "final_answer" {
			l.answer = id
		} else if item["phase"] != "commentary" {
			l.unsupported = true
		}
	default:
		l.unsupported = true
	}
}

func (l *interactiveTrace) frame(p map[string]any) {
	parts, _ := p["content"].([]any)
	if p["role"] == "user" || p["role"] == "developer" {
		if p["role"] == "user" && len(l.Items) != 0 {
			l.unsupported = true
		}
		for _, raw := range parts {
			part, _ := raw.(map[string]any)
			if _, ok := part["text"].(string); !ok || part["type"] != "input_text" {
				l.unsupported = true
			}
		}
		return
	}
	if len(parts) != 1 || len(l.Items) == 0 || p["status"] != "completed" || p["role"] != "assistant" {
		l.unsupported = true
		return
	}
	id := l.Items[len(l.Items)-1]
	part, _ := parts[0].(map[string]any)
	text, _ := part["text"].(string)
	if p["id"] != id || p["phase"] != "final_answer" && p["phase"] != "commentary" || part["type"] != "output_text" || !l.MatchesMessage(id, text) || (l.answer == id) != (p["phase"] == "final_answer") {
		l.unsupported = true
	}
	l.delivered++
}

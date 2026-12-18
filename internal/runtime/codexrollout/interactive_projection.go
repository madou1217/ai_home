package codexrollout

import (
	"crypto/sha256"
	"encoding/json"
)

// DoLedger is evidence for a failed projection, not a successful Do. A
// terminal ledger and a non-interactive mixed-exit ledger are disjoint.
// Command start order can differ from the completion order used by RPC.
type DoLedger struct {
	Terminal                       string
	TerminalStarted, TerminalEnded int64
	Writes, Nonzero                int
	Exits                          map[string]int64
	Starts, Items                  []string
	messages                       map[string][sha256.Size]byte
	masked                         map[string]projectionCommand
}

func (l *DoLedger) MatchesMessage(id, text string) bool {
	h, ok := l.messages[id]
	return ok && text != "" && sha256.Sum256([]byte(text)) == h
}

// Track the extra constraints without changing which pre-existing non-tty
// ledgers can be inspected. Never retain command output or terminal input.
type interactiveTrace struct {
	DoLedger
	unsupported   bool
	login         map[string]bool
	summaryID     string
	summaryBytes  int
	summaryDigest [sha256.Size]byte
	answer        string
	delivered     int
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
		case !poll && k == "justification":
			if _, ok := v.(string); !ok {
				l.unsupported = true
			}
		case !poll && k == "prefix_rule":
			if _, ok := v.([]any); !ok {
				l.unsupported = true
			}
		case !poll && k == "sandbox_permissions":
			if v != "use_default" {
				l.unsupported = true
			}
		case !poll && k == "shell":
			if shell, ok := v.(string); !ok || shell == "" || len(shell) > 128 {
				l.unsupported = true
			}
		default:
			l.unsupported = true
		}
	}
	if poll {
		return
	}
	l.Starts = append(l.Starts, id)
	if login, ok := args["login"]; ok && login != true && login != false {
		l.unsupported = true
	}
	if tty, ok := args["tty"]; ok && tty != true && tty != false {
		l.unsupported = true
	}
	l.login[id] = args["login"] != false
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
		flag := "-c"
		if l.login[id] {
			flag = "-lc"
		}
		if len(argv) != 3 || argv[1] != flag {
			l.unsupported = true
		} else {
			l.recordMaskedDisplay(id, argv, item)
		}
	case "FileChange":
		if item["status"] != "completed" {
			l.unsupported = true
		}
	case "Reasoning", "UserMessage", "ContextCompaction":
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
		phase, _ := item["phase"].(string)
		if phase == "final_answer" {
			l.answer = id
		} else if phase != "commentary" && phase != "" {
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
	// The native summarizer emits a final_answer frame with no timeline
	// item. It is not a user-visible reply. Bind it to the next actual
	// compaction, never to a tool or the eventual answer.
	if p["id"] != id && l.answer == "" && p["phase"] == "final_answer" && part["type"] == "output_text" && text != "" {
		key, _ := p["id"].(string)
		// Cross-protocol providers name the summarizer frame with their own
		// assistant item id instead of msg_; the compaction digest binds it.
		if key == "" || l.summaryID != "" || l.delivered != len(l.messages) {
			l.unsupported = true
		}
		l.summaryID, l.summaryBytes, l.summaryDigest = key, len(text), sha256.Sum256([]byte(text))
		return
	}
	phase, _ := p["phase"].(string)
	if p["id"] != id || phase != "final_answer" && phase != "commentary" && phase != "" || part["type"] != "output_text" || !l.MatchesMessage(id, text) || phase != "" && (l.answer == id) != (phase == "final_answer") {
		l.unsupported = true
	}
	l.delivered++
}

func (l *interactiveTrace) observeSummary(kind string, payload map[string]any) {
	if l.summaryBytes == 0 || kind == "token_usage_record" || kind == "event_msg" && payload["type"] == "token_count" {
		return
	}
	msg, _ := payload["message"].(string)
	if kind != "compacted" || len(msg) < l.summaryBytes || sha256.Sum256([]byte(msg[len(msg)-l.summaryBytes:])) != l.summaryDigest {
		l.unsupported = true
	}
	l.summaryBytes = 0
	l.summaryID = ""
}

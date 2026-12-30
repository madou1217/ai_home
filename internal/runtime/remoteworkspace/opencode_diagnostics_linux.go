//go:build linux

package remoteworkspace

import (
	"fmt"
	"io"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
)

const (
	openCodeDiagnosticCallLimit  = 128
	openCodeDiagnosticEventLimit = 256
	openCodeDiagnosticIDLimit    = 256
)

// openCodeDiagnostics is display-only. It never supplies identity, permissions,
// tool arguments, or a decision to the authority bridge. Raw fields are never
// inspected: unknown tool/error information stays unknown rather than guessed.
// Bounds apply independently to startup and to each actual prompt turn.
type openCodeDiagnostics struct {
	mu                           sync.Mutex
	out                          io.Writer
	sessionID                    string // correlation only; never printed or persisted
	turn                         uint64
	active, limited, writeFailed bool
	events                       int
	calls                        map[string]openCodeDiagnosticCall
}

type openCodeDiagnosticCall struct {
	ordinal            int
	name, kind, status string // fixed projections only, never raw strings
}

type openCodeDiagnosticField struct {
	value, source string
}

func newOpenCodeDiagnostics(out io.Writer) *openCodeDiagnostics {
	return &openCodeDiagnostics{out: out}
}

func (d *openCodeDiagnostics) bindSession(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessionID = id
}

func (d *openCodeDiagnostics) beginTurn() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.turn++
	d.active, d.limited, d.events = true, false, 0
	d.calls = make(map[string]openCodeDiagnosticCall)
	d.emitLocked("turn_begin", 0, openCodeDiagnosticCall{}, openCodeDiagnosticCall{})
}

func (d *openCodeDiagnostics) endTurn() {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Boundary only, not a statement that any tool or business task succeeded.
	d.emitLocked("turn_end", 0, openCodeDiagnosticCall{}, openCodeDiagnosticCall{})
	d.active, d.calls = false, nil
}

func openCodeDiagnosticName(name string) string {
	switch name {
	case "read", "edit", "write", "execute", "shell", "aih_authority_exec":
		return name
	default:
		return "OTHER"
	}
}

func openCodeDiagnosticKind(kind string) string {
	switch kind {
	case "read", "edit", "delete", "move", "search", "execute", "think", "fetch", "switch_mode", "other":
		return kind
	default:
		return "UNKNOWN"
	}
}

func openCodeDiagnosticStatus(status string) string {
	switch status {
	case "pending", "in_progress", "completed", "failed":
		return status
	default:
		return "UNKNOWN"
	}
}

func openCodeDiagnosticCurrent(raw string, project func(string) string) string {
	if raw == "" {
		return "" // the adapter does not distinguish absent from explicit empty
	}
	return project(raw)
}

func openCodeDiagnosticSelect(current, prior string) openCodeDiagnosticField {
	if current != "" {
		return openCodeDiagnosticField{value: current, source: "CURRENT"}
	}
	if prior != "" {
		return openCodeDiagnosticField{value: prior, source: "PRIOR"}
	}
	return openCodeDiagnosticField{value: "EMPTY_OR_OMITTED", source: "UNAVAILABLE"}
}

func (d *openCodeDiagnostics) toolEvent(event acpclient.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.limited || d.writeFailed || event.ToolCall == nil {
		return
	}
	if !d.active || d.sessionID == "" || event.SessionID != d.sessionID {
		d.emitLocked("tool_outside_current_turn", 0, openCodeDiagnosticCall{}, openCodeDiagnosticCall{})
		return
	}
	label := "tool_call"
	if event.Kind == acpclient.EventToolUpdate {
		label = "tool_update"
	} else if event.Kind != acpclient.EventToolCall {
		return
	}
	call := event.ToolCall
	current := openCodeDiagnosticCall{
		name:   openCodeDiagnosticCurrent(call.Name, openCodeDiagnosticName),
		kind:   openCodeDiagnosticCurrent(call.Kind, openCodeDiagnosticKind),
		status: openCodeDiagnosticCurrent(call.Status, openCodeDiagnosticStatus),
	}
	// Invalid correlation keys are neither printed nor retained. Their current
	// safe fields can still be displayed, without claiming prior identity.
	if call.ID == "" || len(call.ID) > openCodeDiagnosticIDLimit {
		d.emitLocked("tool_uncorrelated", 0, current, openCodeDiagnosticCall{})
		return
	}
	prior, found := d.calls[call.ID]
	if !found {
		if len(d.calls) >= openCodeDiagnosticCallLimit {
			d.limitLocked("CALL_LIMIT")
			return
		}
		prior.ordinal = len(d.calls) + 1
	}
	d.emitLocked(label, prior.ordinal, current, prior)
	// This merge is display-only and is never passed to RequestPermission.
	saved := prior
	if current.name != "" {
		saved.name = current.name
	}
	if current.kind != "" {
		saved.kind = current.kind
	}
	if current.status != "" {
		saved.status = current.status
	}
	d.calls[call.ID] = saved
}

func (d *openCodeDiagnostics) mcpStage(stage string) {
	// Call sites occur only after real request authentication and validation.
	// Accepted/attempted does not mean that the client received or used a tool.
	switch stage {
	case "initialize_reply_attempted", "initialized_accepted", "tools_list_reply_attempted":
	default:
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.emitLocked(stage, 0, openCodeDiagnosticCall{}, openCodeDiagnosticCall{})
}

func (d *openCodeDiagnostics) emitLocked(event string, ordinal int, current, prior openCodeDiagnosticCall) {
	if d.out == nil || d.limited || d.writeFailed {
		return
	}
	// Reserve the last record for a single explicit limit notice. All records,
	// including boundaries and MCP stages, share the 256-record phase budget.
	if d.events >= openCodeDiagnosticEventLimit-1 {
		d.limitLocked("EVENT_LIMIT")
		return
	}
	name := openCodeDiagnosticSelect(current.name, prior.name)
	kind := openCodeDiagnosticSelect(current.kind, prior.kind)
	status := openCodeDiagnosticSelect(current.status, prior.status)
	d.events++
	// No typed error has been proven on normalized ACP ToolCall. Do not inspect
	// Title, RawInput, RawOutput, messages, HTTP headers, URLs or credentials.
	_, err := fmt.Fprintf(d.out, "\n[opencode diagnostic] turn=%d event=%s call=%d name=%s name_source=%s kind=%s kind_source=%s status=%s status_source=%s error_class=UNKNOWN\n",
		d.turn, event, ordinal, name.value, name.source, kind.value, kind.source, status.value, status.source)
	d.writeFailed = err != nil
}

func (d *openCodeDiagnostics) limitLocked(reason string) {
	if d.limited {
		return
	}
	d.limited = true
	if d.out == nil || d.writeFailed || d.events >= openCodeDiagnosticEventLimit {
		return
	}
	d.events++
	_, err := fmt.Fprintf(d.out, "\n[opencode diagnostic] turn=%d event=DIAGNOSTIC_LIMIT_REACHED reason=%s error_class=UNKNOWN\n", d.turn, reason)
	d.writeFailed = err != nil
}

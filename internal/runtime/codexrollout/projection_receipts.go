package codexrollout

import (
	"crypto/sha256"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var processOutputHeader = regexp.MustCompile(`^Chunk ID: [0-9a-f]+\nWall time: [0-9.]+ seconds\nProcess (?:exited with code ([0-9]{1,3})|running with session ID ([1-9][0-9]*))\n`)
var patchOutputHeader = regexp.MustCompile(`^Wall time: [0-9.]+ seconds\nOutput:\nExit code: 0\nWall time: [0-9.]+ seconds\nOutput:\nSuccess\. Updated the following files:\n(?:[AMD] [^\n]+\n)+$`)

// An exec may first return a handle, then one or more writes/polls BEFORE
// CommandExecution arrives. A handle only permits the next poll, not a
// successful exit. Bind its entire chain to one eventual process receipt.
type executionCalls struct {
	projectionCalls
	trace     *interactiveTrace
	exits     map[string]int64
	available map[string]string // handle -> original exec call
	handles   map[string]string // original exec call -> unique handle
	polling   map[string]string // outstanding poll call -> original exec call
	rejected  map[string]bool   // exec_command refused before process creation
}

func newExecutionCalls() executionCalls {
	return executionCalls{
		projectionCalls: projectionCalls{map[string]bool{}, map[string]string{}, map[string]bool{}},
		trace:           &interactiveTrace{login: map[string]bool{}, DoLedger: DoLedger{messages: map[string][sha256.Size]byte{}}},
		available:       map[string]string{}, handles: map[string]string{}, polling: map[string]string{}, exits: map[string]int64{}, rejected: map[string]bool{},
	}
}

func (c executionCalls) accepts(p map[string]any, cwd string, at int64) bool {
	args, ok := c.response(p, cwd, true)
	if !ok {
		return false
	}
	id := p["call_id"].(string)
	if p["type"] == "function_call" {
		if p["status"] != "completed" {
			return false
		}
		if c.trace.answer != "" {
			c.trace.unsupported = true
		}
		c.trace.call(id, args, p["name"] == "write_stdin", at)
		if p["name"] == "write_stdin" {
			handle := args["session_id"].(json.Number).String()
			owner := c.available[handle]
			if owner == "" || owner == c.trace.Terminal && c.trace.TerminalEnded != 0 {
				return false
			}
			if args["chars"] != "" {
				if owner != c.trace.Terminal {
					return false
				}
				c.trace.Writes++
			}
			delete(c.available, handle)
			c.polling[id] = owner
		}
		return true
	}
	out, _ := p["output"].(string)
	owner, poll := c.polling[id]
	if poll {
		delete(c.polling, id)
	} else {
		owner = id
	}
	if strings.HasPrefix(out, "exec_command failed: ") {
		if poll || c.commands[id] == "" || c.rejected[id] {
			return false
		}
		c.rejected[id] = true
		delete(c.commands, id)
		return true
	}
	if patchOutputHeader.MatchString(out) {
		return !poll && c.commands[id] != "" && strings.HasPrefix(c.commands[id], "apply_patch ")
	}
	m := processOutputHeader.FindStringSubmatch(out)
	if m == nil {
		return false
	}
	if m[2] == "" {
		code, err := strconv.ParseInt(m[1], 10, 16)
		if err != nil || code > 255 || strconv.FormatInt(code, 10) != m[1] {
			return false
		}
		if _, seen := c.exits[owner]; seen || owner == c.trace.Terminal && c.trace.TerminalEnded == 0 {
			return false
		}
		c.exits[owner] = code
		return true
	}
	handle := m[2]
	if c.available[handle] != "" || poll && c.handles[owner] != handle || owner == c.trace.Terminal && c.trace.TerminalEnded != 0 {
		return false
	}
	c.handles[owner] = handle
	c.available[handle] = owner
	return true
}

func (c executionCalls) closed(p *ClosedProjection) bool {
	if len(c.available) != 0 || len(c.polling) != 0 {
		return false
	}
	for id, handle := range c.handles {
		if p.Commands[id].process != handle {
			return false
		}
	}
	for id, code := range p.exits {
		if got, ok := c.exits[id]; !ok || got != code {
			return false
		}
		if code != 0 {
			c.trace.Nonzero++
		}
	}
	l := c.trace
	starts := make([]string, 0, len(l.Starts))
	for _, id := range l.Starts {
		if p.Items[id] == "CommandExecution" {
			starts = append(starts, id)
		}
	}
	l.Starts = starts
	if l.Terminal == "" && l.Nonzero == 0 {
		return true
	}
	if l.unsupported || l.answer == "" || l.delivered != len(l.messages) || l.summaryBytes != 0 || p.Items[l.summaryID] != "" || len(c.exits) != len(p.exits) {
		return false
	}
	if l.Terminal == "" {
		// Only empty polls. Each positive exit has already matched both the
		// function output and its native command item; RPC must still agree.
		// A first Do turn can legitimately contain failed probe commands.
		if l.Writes != 0 || l.Nonzero >= len(p.Commands) {
			return false
		}
	} else {
		if p.Previous != "" || l.Writes == 0 || p.exits[l.Terminal] != 0 || c.handles[l.Terminal] == "" || len(p.Compactions) != 0 || l.summaryID != "" {
			return false
		}
		for _, login := range l.login {
			if login {
				return false
			}
		}
	}
	for id := range c.pending {
		if c.commands[id] == "" && p.Items[id] != "" {
			return false
		}
	}
	l.Exits = p.exits
	p.DoLedger = &l.DoLedger
	return true
}

// Previous non-zero commands are historical, not commands of the held Do.
// Never substitute a synthetic interrupted -1 or guess a missing exit.
type priorFailure struct {
	projectionCommand
	exit int64
}

func failedCommand(item map[string]any, cwd string) priorFailure {
	number, _ := item["exit_code"].(json.Number)
	exit, err := number.Int64()
	pid, _ := item["process_id"].(string)
	argv, _ := item["command"].([]any)
	if err != nil || exit < 1 || exit > 255 || pid == "" || item["source"] != "unified_exec_startup" || item["cwd"] != (&url.URL{Scheme: "file", Path: cwd}).String() || len(argv) != 3 {
		return priorFailure{}
	}
	shell, _ := argv[0].(string)
	flag, _ := argv[1].(string)
	script, _ := argv[2].(string)
	if !strings.HasPrefix(shell, "/") || strings.ContainsAny(shell, " \t\r\n\x00") || flag != "-c" && flag != "-lc" || script == "" || strings.ContainsRune(script, 0) {
		return priorFailure{}
	}
	return priorFailure{projectionCommand{pid, commandDigest(shell, flag, script)}, exit}
}

func (p *ClosedProjection) PreviousCommandFailed(id string) bool {
	_, failed := p.previousFailures[id]
	return failed
}

func (p *ClosedProjection) MatchesPreviousFailure(id, process, display string, exit int64) bool {
	rec, ok := p.previousFailures[id]
	return ok && exit > 0 && exit == rec.exit && rec.matches(process, display)
}

// Keep only timing and identity. A summary or a UI settlement alone is
// not evidence that compaction completed on the original thread.
type CompactionReceipt struct{ Start, End int64 }

func (p *ClosedProjection) recordCompaction(event, item map[string]any, compactedAt, at int64) bool {
	start, _ := event["started_at_ms"].(json.Number)
	end, _ := event["completed_at_ms"].(json.Number)
	a, e1 := start.Int64()
	b, e2 := end.Int64()
	if e1 != nil || e2 != nil || a < p.StartedAt || a > compactedAt || b < compactedAt || b > at || item["status"] != nil {
		return false
	}
	p.Compactions[item["id"].(string)] = CompactionReceipt{a, b}
	return true
}

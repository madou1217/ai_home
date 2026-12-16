package codexrollout

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

var processOutputHeader = regexp.MustCompile(`^Chunk ID: [0-9a-f]+\nWall time: [0-9.]+ seconds\nProcess (?:exited with code ([0-9]{1,3})|running with session ID ([1-9][0-9]*))\n`)

// An exec may first return a handle, then one or more empty polls BEFORE
// CommandExecution arrives. A handle only permits the next poll, not a
// successful exit. Bind its entire chain to one eventual process receipt.
type executionCalls struct {
	projectionCalls
	available map[string]string // handle -> original exec call
	handles   map[string]string // original exec call -> unique handle
	polling   map[string]string // outstanding poll call -> original exec call
}

func newExecutionCalls() executionCalls {
	return executionCalls{projectionCalls{map[string]bool{}, map[string]string{}, map[string]bool{}}, map[string]string{}, map[string]string{}, map[string]string{}}
}

func (c executionCalls) accepts(p map[string]any, cwd string) bool {
	args, ok := c.response(p, cwd)
	if !ok {
		return false
	}
	id := p["call_id"].(string)
	if p["type"] == "function_call" {
		if p["status"] != "completed" {
			return false
		}
		if p["name"] == "write_stdin" {
			handle := args["session_id"].(json.Number).String()
			owner := c.available[handle]
			if owner == "" {
				return false
			}
			delete(c.available, handle)
			c.polling[id] = owner
		}
		return true
	}
	out, _ := p["output"].(string)
	m := processOutputHeader.FindStringSubmatch(out)
	if m == nil {
		return false
	}
	owner, poll := c.polling[id]
	if poll {
		delete(c.polling, id)
	} else {
		owner = id
	}
	if m[2] == "" {
		return m[1] == "0"
	}
	handle := m[2]
	if c.available[handle] != "" || poll && c.handles[owner] != handle {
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

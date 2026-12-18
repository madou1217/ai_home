package codexrollout

import (
	"regexp"
	"strings"
)

// The native display redactor may swallow the end of a JavaScript object
// and the next field label up to a quote. Recognize only a property read,
// never a password literal, an arbitrary expression or a wildcard match.
var passwordProperty = regexp.MustCompile(`([,{]password:)[A-Za-z_$][A-Za-z0-9_$]{0,63}\.password(\}:\{[A-Za-z_$][A-Za-z0-9_$]{0,63}:)?['"]`)
var passwordAssignment = regexp.MustCompile(`(\bpassword\s*=\s*)(password)(\b)`)

func (l *DoLedger) recordMaskedDisplay(id string, argv []any, item map[string]any) {
	// The call arguments and the actual three-element argv have already
	// matched exactly. Require a third intact copy in the parsed action.
	script, _ := argv[2].(string)
	const marker = "[REDACTED_SECRET]"
	if strings.Contains(script, marker) {
		return
	}
	actions, _ := item["parsed_cmd"].([]any)
	if len(actions) != 1 {
		return
	}
	action, _ := actions[0].(map[string]any)
	if len(action) != 2 || action["type"] != "unknown" || action["cmd"] != script {
		return
	}
	pid, _ := item["process_id"].(string)
	var masked string
	if m := passwordProperty.FindAllStringSubmatchIndex(script, 2); len(m) == 1 {
		masked = script[:m[0][3]] + marker + script[m[0][1]-1:]
	} else if m := passwordAssignment.FindAllStringSubmatchIndex(script, 2); len(m) == 1 {
		tail := m[0][5]
		if tail < len(script) && script[tail] == ';' {
			tail++
		}
		masked = script[:m[0][4]] + marker + script[tail:]
	} else {
		return
	}
	if l.masked == nil {
		l.masked = make(map[string]projectionCommand)
	}
	l.masked[id] = projectionCommand{pid, commandDigest(argv[0].(string), argv[1].(string), masked)}
}

// A masked display is only evidence when the persisted start and completion
// agree with each other and the RPC display. Never use it for missing exits.
func (p *ClosedProjection) MatchesPersistedCommand(id, process, display string) bool {
	if p.MatchesCommand(id, process, display) {
		return true
	}
	l := p.DoLedger
	if l == nil || l.Terminal != "" {
		return false
	}
	masked, ok := l.masked[id]
	return ok && masked.matches(process, display)
}

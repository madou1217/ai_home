package codexrollout

import (
	"crypto/sha256"
	"strings"
)

// The rollout records argv, but a thread/read receipt contains a quoted
// display string. Commit to all three arguments, not just the command ID.
// Never interpret a receipt with a shell, or store the command in the proof.
type projectionCommand struct {
	process string
	argv    [sha256.Size]byte
}

func commandDigest(shell, flag, script string) [sha256.Size]byte {
	return sha256.Sum256([]byte(shell + "\x00" + flag + "\x00" + script))
}

func (p *ClosedProjection) MatchesCommand(id, process, display string) bool {
	command, ok := p.Commands[id]
	return ok && command.matches(process, display)
}

func (command projectionCommand) matches(process, display string) bool {
	if process == "" || process != command.process || strings.ContainsRune(display, 0) {
		return false
	}
	shell, rest, ok := strings.Cut(display, " ")
	flag, quoted, split := strings.Cut(rest, " ")
	if !ok || !split || (flag != "-lc" && flag != "-c") {
		return false
	}
	script, valid := literalScript(quoted)
	return valid && command.argv == commandDigest(shell, flag, script)
}

// Accept only adjacent, quoted literal fragments of one argument. Reject
// expansion, additional words, shell syntax and ambiguous escapes.
func literalScript(text string) (string, bool) {
	var out strings.Builder
	for len(text) > 0 {
		quote := text[0]
		if quote == '\\' && len(text) >= 2 && text[1] == '\'' {
			// Shell-escaped single quote between adjacent literal fragments.
			out.WriteByte('\'')
			text = text[2:]
			continue
		}
		if quote != '\'' && quote != '"' {
			return "", false
		}
		text = text[1:]
		for len(text) > 0 && text[0] != quote {
			if quote == '"' {
				switch text[0] {
				case '$', '`':
					return "", false
				case '\\':
					if len(text) < 2 || !strings.ContainsRune("\\\"$`", rune(text[1])) {
						return "", false
					}
					text = text[1:]
				}
			}
			out.WriteByte(text[0])
			text = text[1:]
		}
		if len(text) == 0 {
			return "", false
		}
		text = text[1:]
	}
	return out.String(), out.Len() > 0
}

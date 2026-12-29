package terminaltitle

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	commandArgsPattern = regexp.MustCompile(`(?is)<command-args>([\s\S]*?)</command-args>`)
	commandNamePattern = regexp.MustCompile(`(?is)<command-name>([\s\S]*?)</command-name>`)
	markupPattern      = regexp.MustCompile(`<[^>]+>`)
)

var observedTitleNoisePrefixes = []string{
	"caveat:", "<local-command", "<command-name>", "<command-args>",
	"<local-command-stdout", "<local-command-stderr", "<system-reminder",
}

var observedTitleNoise = map[string]bool{
	"warmup": true, "未命名会话": true, "thinking": true, "running": true,
	"working": true, "esc to interrupt": true, "ready": true,
	"aih": true, "tmux": true, "zsh": true, "bash": true, "fish": true, "sh": true, "node": true,
	"antigravity cli": true,
}

// observedTitleGeneric is the provider's default title before it has a topic.
// Keeping it would hide a real transcript-derived name.
var observedTitleGeneric = map[string]bool{
	"claude": true, "claude code": true, "codex": true, "chatgpt": true,
	"gemini": true, "agy": true, "antigravity": true, "qoder": true,
	"qoder cn": true, "codebuddy": true, "codebuddy cn": true, "opencode": true,
	"workbuddy": true, "workbuddy cn": true, "zcode": true, "kimi": true,
	"kiro": true, "grok": true, "cline": true,
}

var observedTitleSlashNoise = map[string]bool{
	"/clear": true, "/compact": true, "/resume": true, "/help": true,
	"/exit": true, "/quit": true, "/status": true,
}

// NormalizeObservedTitle turns a provider-written terminal title into a
// displayable session label. Spinner/status markers are removed; trailing
// " | <project>" and " | <status>" decorations are dropped when they merely
// repeat context already visible on the card.
func NormalizeObservedTitle(value, hostname, project string) string {
	text := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == 0x1b {
			return -1
		}
		return r
	}, value)
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	if match := commandArgsPattern.FindStringSubmatch(text); len(match) > 1 && strings.TrimSpace(match[1]) != "" {
		text = strings.TrimSpace(match[1])
	} else if match := commandNamePattern.FindStringSubmatch(text); len(match) > 1 && strings.TrimSpace(match[1]) != "" {
		text = strings.TrimSpace(match[1])
	}
	text = strings.TrimSpace(markupPattern.ReplaceAllString(text, " "))
	text = stripProviderTitlePrefix(text)
	text = strings.TrimSpace(strings.TrimLeftFunc(text, IsStatusMarker))
	text = strings.Join(strings.Fields(text), " ")
	text = trimTitleDecorations(text, project)
	if text == "" {
		return ""
	}
	// A provider that has no thread title yet writes the cwd basename
	// (Codex: "ai_home"). That is context, not a session name; let the caller
	// fall back to the native title.
	if project = strings.TrimSpace(project); project != "" && strings.EqualFold(text, project) {
		return ""
	}
	lower := strings.ToLower(text)
	if observedTitleNoise[lower] || observedTitleSlashNoise[lower] || observedTitleGeneric[lower] {
		return ""
	}
	if hostname != "" && strings.EqualFold(text, hostname) {
		return ""
	}
	for _, prefix := range observedTitleNoisePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return ""
		}
	}
	return Clean(text, SessionLabelRunes)
}

// stripProviderTitlePrefix removes a provider's self-branding prefix from its OSC
// title (for example AGY's "Antigravity CLI · <topic>"): the provider label already
// has its own title frame, so repeating the brand inside SessionLabel wastes width.
func stripProviderTitlePrefix(text string) string {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"antigravity cli · ", "antigravity cli - ", "antigravity cli: "} {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):])
		}
	}
	return trimmed
}

// trimTitleDecorations removes the provider's " | cwd" / " | Ready" suffixes.
func trimTitleDecorations(text, project string) string {
	cleaned := strings.TrimSpace(text)
	project = strings.TrimSpace(project)
	for {
		index := strings.LastIndex(cleaned, " | ")
		if index <= 0 {
			return cleaned
		}
		tail := strings.TrimSpace(cleaned[index+3:])
		if tail == "" {
			return strings.TrimSpace(cleaned[:index])
		}
		if project != "" && strings.EqualFold(tail, project) {
			cleaned = strings.TrimSpace(cleaned[:index])
			continue
		}
		if observedTitleNoise[strings.ToLower(tail)] || isShortStatusTail(tail) {
			cleaned = strings.TrimSpace(cleaned[:index])
			continue
		}
		return cleaned
	}
}

func isShortStatusTail(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	switch lower {
	case "idle", "busy", "done", "ready", "waiting", "plan", "auto", "accept-edits":
		return true
	}
	return false
}

// IsStatusMarker reports runes that providers use as activity markers in front
// of a title (braille spinners, ✳/◇/…).
func IsStatusMarker(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	if r >= 0x2800 && r <= 0x28FF {
		return true
	}
	switch r {
	case '*', '·', '•', '∙', '◦', '⏺', '✳', '✻', '✽', '✢', '✶', '✷', '✸', '✹', '✺', '❋', '◇', '◆', '◈', '○', '●', '◐', '◓', '◑', '◒':
		return true
	}
	return false
}

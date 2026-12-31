package terminalhost

import (
	"io"
	"strings"
)

// CLIAgentIdentity identifies the provider session for terminal agent UI.
type CLIAgentIdentity struct {
	Provider  string
	SessionID string
	CWD       string
	Project   string
}

// CLIAgentAnnouncer is implemented by hosts that can tell the terminal which
// CLI agent owns the current pane without relying on the typed command text.
// Reattaching a persistent session through aih ss would otherwise leave Warp
// with a generic terminal icon instead of the provider icon.
type CLIAgentAnnouncer interface {
	AnnounceCLIAgent(out io.Writer, identity CLIAgentIdentity) bool
}

// WarpAgent is one provider's Warp CLI-agent identity. SettingsName is the
// serialized CLIAgent value accepted by cli_agent_toolbar_enabled_commands;
// EventName is the command-prefix identifier accepted by OSC 777 events.
type WarpAgent struct {
	SettingsName string
	EventName    string
}

// WarpAgentForProvider maps an aih provider to a Warp-recognized CLI agent.
// Warp ships no CodeBuddy/WorkBuddy brand asset and rejects unknown CLIAgent
// names, so the codebuddy family borrows Claude's icon and behavior; the
// family CLI shares the Claude Code command/hook surface.
func WarpAgentForProvider(provider string) (WarpAgent, bool) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex":
		return WarpAgent{SettingsName: "Codex", EventName: "codex"}, true
	case "claude":
		return WarpAgent{SettingsName: "Claude", EventName: "claude"}, true
	case "gemini":
		return WarpAgent{SettingsName: "Gemini", EventName: "gemini"}, true
	case "agy":
		return WarpAgent{SettingsName: "Antigravity", EventName: "antigravity"}, true
	case "opencode":
		return WarpAgent{SettingsName: "OpenCode", EventName: "opencode"}, true
	case "grok":
		return WarpAgent{SettingsName: "Grok", EventName: "grok"}, true
	case "kiro":
		return WarpAgent{SettingsName: "Kiro", EventName: "kiro"}, true
	case "codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
		return WarpAgent{SettingsName: "Claude", EventName: "claude"}, true
	default:
		return WarpAgent{}, false
	}
}

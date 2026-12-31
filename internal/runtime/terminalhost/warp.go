package terminalhost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

type controlCommand struct {
	path   string
	prefix []string
}

type warpDriver struct{}

func (warpDriver) Detect(env map[string]string) (Identity, bool) {
	program := strings.ToLower(strings.TrimSpace(env["TERM_PROGRAM"]))
	if program != "warpterminal" && program != "warp" &&
		envValue(env, "WARP_IS_LOCAL_SHELL_SESSION", "WARP_SESSION_ID", "WARP_TERMINAL_SESSION_UUID", "WARP_FOCUS_URL") == "" {
		return Identity{}, false
	}
	sessionID := envValue(env, "WARP_TERMINAL_SESSION_UUID")
	if sessionID == "" {
		sessionID = warpSessionIDFromFocusURL(envValue(env, "WARP_FOCUS_URL"))
	}
	return Identity{Kind: KindWarp, Program: strings.TrimSpace(env["TERM_PROGRAM"]), SessionID: sessionID}, true
}

func (warpDriver) Open(env map[string]string, identity Identity, deps Deps) Host {
	return &warpHost{identity: identity, env: env, deps: deps}
}

func warpSessionIDFromFocusURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host != "session" {
		return ""
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) == 0 {
		return ""
	}
	return strings.TrimSpace(segments[len(segments)-1])
}

type warpHost struct {
	identity Identity
	env      map[string]string
	deps     Deps
}

func (h *warpHost) Identity() Identity { return h.identity }

func (h *warpHost) Capabilities() Capabilities {
	caps := Capabilities{
		OSC:                 true,
		ManualTitleBehavior: ManualTitlePinned,
		ManualTitleReset:    ManualTitleResetRequiresSetup,
		ResetScope:          ResetScopeActiveTab,
		ResetHint:           "Warp manual tab rename pins the title. Enable Warp Settings > Scripting (Warp Control) so aih can run tab reset-name, or right-click the tab → Rename → clear the field → Enter.",
	}
	if _, ok := h.controlCommand(); ok {
		caps.ManualTitleReset = ManualTitleResetAvailable
		caps.ResetHint = "Warp manual tab rename pins the title; aih clears it through Warp Control while this tab is active."
	}
	return caps
}

// AnnounceCLIAgent tells Warp which CLI agent owns this pane through the
// structured OSC 777 event protocol. Warp registers the agent session (and
// thereby its brand icon and status) even when the typed command is a generic
// aih ss reattach command.
func (h *warpHost) AnnounceCLIAgent(out io.Writer, identity CLIAgentIdentity) bool {
	if out == nil {
		return false
	}
	agent, ok := WarpAgentForProvider(identity.Provider)
	if !ok {
		return false
	}
	payload, err := json.Marshal(struct {
		V         int    `json:"v"`
		Agent     string `json:"agent"`
		Event     string `json:"event"`
		SessionID string `json:"session_id,omitempty"`
		CWD       string `json:"cwd,omitempty"`
		Project   string `json:"project,omitempty"`
	}{
		V:         1,
		Agent:     agent.EventName,
		Event:     "session_start",
		SessionID: strings.TrimSpace(identity.SessionID),
		CWD:       strings.TrimSpace(identity.CWD),
		Project:   strings.TrimSpace(identity.Project),
	})
	if err != nil {
		return false
	}
	_, err = io.WriteString(out, "\x1b]777;notify;warp://cli-agent;"+string(payload)+"\x07")
	return err == nil
}

func (h *warpHost) ResetManualTitle(ctx context.Context) error {
	command, ok := h.controlCommand()
	if !ok {
		return fmt.Errorf("%w: enable Warp Settings > Scripting (Warp Control), or clear the tab title in Warp", ErrManualTitleResetRequiresSetup)
	}
	args := append(append([]string{}, command.prefix...), "tab", "reset-name")
	output, err := h.deps.RunCommand(ctx, command.path, args...)
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return fmt.Errorf("warp tab reset-name: %w: %s", err, detail)
		}
		return fmt.Errorf("warp tab reset-name: %w", err)
	}
	return nil
}

func (h *warpHost) controlCommand() (controlCommand, bool) {
	if !warpControlDiscoveryPresent(h.env, h.deps) {
		return controlCommand{}, false
	}
	if path, err := h.deps.LookPath("warpctrl"); err == nil && strings.TrimSpace(path) != "" {
		return controlCommand{path: strings.TrimSpace(path)}, true
	}
	if h.deps.GOOS != "darwin" {
		return controlCommand{}, false
	}
	candidates := []string{
		"/Applications/Warp.app/Contents/Resources/bin/warpctrl",
		"/Applications/Warp.app/Contents/MacOS/stable",
	}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		if strings.HasSuffix(path, "/warpctrl") {
			return controlCommand{path: path}, true
		}
		return controlCommand{path: path, prefix: []string{"--warpctrl"}}, true
	}
	return controlCommand{}, false
}

func warpControlDiscoveryPresent(env map[string]string, deps Deps) bool {
	dir := strings.TrimSpace(env["WARP_LOCAL_CONTROL_DISCOVERY_DIR"])
	if dir == "" {
		if xdg := strings.TrimSpace(env["XDG_RUNTIME_DIR"]); xdg != "" {
			dir = xdg + "/warp/local-control"
		}
	}
	if dir == "" {
		home := strings.TrimSpace(env["HOME"])
		if home == "" {
			home, _ = deps.UserHomeDir()
		}
		if home == "" {
			return false
		}
		dir = home + "/.warp/local-control"
	}
	entries, err := deps.ReadDir(dir)
	return err == nil && len(entries) > 0
}

package terminalhost

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWarpAgentForProvider(t *testing.T) {
	cases := map[string]WarpAgent{
		"codex":    {SettingsName: "Codex", EventName: "codex"},
		"claude":   {SettingsName: "Claude", EventName: "claude"},
		"gemini":   {SettingsName: "Gemini", EventName: "gemini"},
		"agy":      {SettingsName: "Antigravity", EventName: "antigravity"},
		"opencode": {SettingsName: "OpenCode", EventName: "opencode"},
		"grok":     {SettingsName: "Grok", EventName: "grok"},
		"kiro":     {SettingsName: "Kiro", EventName: "kiro"},
	}
	for provider, want := range cases {
		got, ok := WarpAgentForProvider(provider)
		if !ok || got != want {
			t.Fatalf("WarpAgentForProvider(%q) = %+v, %v; want %+v, true", provider, got, ok, want)
		}
	}
	for _, provider := range []string{"codebuddy", "codebuddycn", "workbuddy", "workbuddycn", "unknown-provider"} {
		if got, ok := WarpAgentForProvider(provider); ok {
			t.Fatalf("WarpAgentForProvider(%q) = %+v, want no Warp agent (must not borrow Claude)", provider, got)
		}
	}
}

func TestWarpHostAnnouncesCLIAgentViaOSC777(t *testing.T) {
	host := Detect(map[string]string{
		"HOME":                       t.TempDir(),
		"TERM_PROGRAM":               "WarpTerminal",
		"WARP_TERMINAL_SESSION_UUID": "warp-uuid",
	}, Deps{GOOS: "linux"})
	announcer, ok := host.(CLIAgentAnnouncer)
	if !ok {
		t.Fatal("Warp host should implement CLIAgentAnnouncer")
	}
	var out bytes.Buffer
	if !announcer.AnnounceCLIAgent(&out, CLIAgentIdentity{
		Provider:  "codex",
		SessionID: "p-ai_home-test",
		CWD:       "/tmp/project",
		Project:   "project",
	}) {
		t.Fatal("AnnounceCLIAgent returned false")
	}
	const prefix = "\x1b]777;notify;warp://cli-agent;"
	sequence := out.String()
	if !strings.HasPrefix(sequence, prefix) || !strings.HasSuffix(sequence, "\x07") {
		t.Fatalf("unexpected OSC 777 envelope: %q", sequence)
	}
	var payload struct {
		V         int    `json:"v"`
		Agent     string `json:"agent"`
		Event     string `json:"event"`
		SessionID string `json:"session_id"`
		CWD       string `json:"cwd"`
		Project   string `json:"project"`
	}
	body := strings.TrimSuffix(strings.TrimPrefix(sequence, prefix), "")
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("invalid OSC 777 JSON %q: %v", body, err)
	}
	if payload.V != 1 || payload.Agent != "codex" || payload.Event != "session_start" ||
		payload.SessionID != "p-ai_home-test" || payload.CWD != "/tmp/project" || payload.Project != "project" {
		t.Fatalf("unexpected OSC 777 payload: %+v", payload)
	}

	for _, provider := range []string{"codebuddy", "codebuddycn", "workbuddy", "workbuddycn"} {
		out.Reset()
		if announcer.AnnounceCLIAgent(&out, CLIAgentIdentity{Provider: provider}) {
			t.Fatalf("%s should not announce a borrowed Warp CLI agent", provider)
		}
		if out.Len() != 0 {
			t.Fatalf("%s announcement wrote %q, want no OSC output", provider, out.String())
		}
	}
}

func TestGenericHostDoesNotAnnounceCLIAgent(t *testing.T) {
	host := Detect(map[string]string{"TERM_PROGRAM": "unknown-terminal"}, Deps{GOOS: "linux"})
	if _, ok := host.(CLIAgentAnnouncer); ok {
		t.Fatal("generic host must not implement CLIAgentAnnouncer")
	}
}

package terminalhost

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWarpAgentForProvider(t *testing.T) {
	cases := map[string]WarpAgent{
		"codex":       {SettingsName: "Codex", EventName: "codex"},
		"claude":      {SettingsName: "Claude", EventName: "claude"},
		"gemini":      {SettingsName: "Gemini", EventName: "gemini"},
		"agy":         {SettingsName: "Antigravity", EventName: "antigravity"},
		"opencode":    {SettingsName: "OpenCode", EventName: "opencode"},
		"grok":        {SettingsName: "Grok", EventName: "grok"},
		"kiro":        {SettingsName: "Kiro", EventName: "kiro"},
		"codebuddy":   {SettingsName: "Claude", EventName: "claude"},
		"codebuddycn": {SettingsName: "Claude", EventName: "claude"},
		"workbuddy":   {SettingsName: "Claude", EventName: "claude"},
		"workbuddycn": {SettingsName: "Claude", EventName: "claude"},
	}
	for provider, want := range cases {
		got, ok := WarpAgentForProvider(provider)
		if !ok || got != want {
			t.Fatalf("WarpAgentForProvider(%q) = %+v, %v; want %+v, true", provider, got, ok, want)
		}
	}
	if got, ok := WarpAgentForProvider("unknown-provider"); ok {
		t.Fatalf("unknown provider should not map, got %+v", got)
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

	out.Reset()
	if !announcer.AnnounceCLIAgent(&out, CLIAgentIdentity{Provider: "workbuddycn"}) {
		t.Fatal("workbuddycn should announce borrowed Warp agent")
	}
	body = strings.TrimSuffix(strings.TrimPrefix(out.String(), prefix), "")
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("invalid borrowed agent JSON %q: %v", body, err)
	}
	if payload.Agent != "claude" {
		t.Fatalf("workbuddycn Warp event agent = %q, want claude", payload.Agent)
	}
}

func TestGenericHostDoesNotAnnounceCLIAgent(t *testing.T) {
	host := Detect(map[string]string{"TERM_PROGRAM": "unknown-terminal"}, Deps{GOOS: "linux"})
	if _, ok := host.(CLIAgentAnnouncer); ok {
		t.Fatal("generic host must not implement CLIAgentAnnouncer")
	}
}

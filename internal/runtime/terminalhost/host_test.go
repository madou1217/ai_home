package terminalhost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type runCall struct {
	name string
	args []string
}

func recordingRunner(calls *[]runCall, out []byte, err error) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		copied := append([]string(nil), args...)
		*calls = append(*calls, runCall{name: name, args: copied})
		return out, err
	}
}

func TestDetectTerminalKinds(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		wantKind Kind
		wantID   string
	}{
		{name: "warp", env: map[string]string{"TERM_PROGRAM": "WarpTerminal", "WARP_TERMINAL_SESSION_UUID": "warp-session"}, wantKind: KindWarp, wantID: "warp-session"},
		{name: "warp focus url fallback", env: map[string]string{"WARP_FOCUS_URL": "warp://session/abc123"}, wantKind: KindWarp, wantID: "abc123"},
		{name: "iterm2", env: map[string]string{"TERM_PROGRAM": "iTerm.app", "ITERM_SESSION_ID": "w0t0p0:ABC"}, wantKind: KindITerm2, wantID: "w0t0p0:ABC"},
		{name: "apple terminal", env: map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, wantKind: KindAppleTerminal},
		{name: "kitty", env: map[string]string{"KITTY_WINDOW_ID": "7", "TERM": "xterm-kitty"}, wantKind: KindKitty, wantID: "7"},
		{name: "wezterm", env: map[string]string{"WEZTERM_PANE": "3", "TERM_PROGRAM": "WezTerm"}, wantKind: KindWezTerm, wantID: "3"},
		{name: "ghostty", env: map[string]string{"TERM_PROGRAM": "ghostty"}, wantKind: KindGhostty},
		{name: "konsole", env: map[string]string{"KONSOLE_DBUS_SESSION": "/Sessions/1"}, wantKind: KindKonsole, wantID: "/Sessions/1"},
		{name: "windows terminal", env: map[string]string{"WT_SESSION": "wt-session", "WT_PROFILE_ID": "profile"}, wantKind: KindWindowsTerminal, wantID: "wt-session"},
		{name: "generic", env: map[string]string{"TERM_PROGRAM": "some-terminal"}, wantKind: KindGeneric},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			env := map[string]string{"HOME": home}
			for key, value := range tc.env {
				env[key] = value
			}
			host := Detect(env, Deps{GOOS: "linux"})
			identity := host.Identity()
			if identity.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q", identity.Kind, tc.wantKind)
			}
			if identity.SessionID != tc.wantID {
				t.Fatalf("SessionID = %q, want %q", identity.SessionID, tc.wantID)
			}
			if !host.Capabilities().OSC {
				t.Fatalf("OSC capability should be true for %q", tc.wantKind)
			}
		})
	}
}

func TestWarpManualTitleCapabilityAndReset(t *testing.T) {
	home := t.TempDir()
	discovery := filepath.Join(home, ".warp", "local-control")
	if err := os.MkdirAll(discovery, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(discovery, "instance.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"HOME":                       home,
		"TERM_PROGRAM":               "WarpTerminal",
		"WARP_TERMINAL_SESSION_UUID": "9901963fc0904f7a95081eb0e1c0bc9b",
	}
	var calls []runCall
	host := Detect(env, Deps{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "warpctrl" {
				return "/fake/warpctrl", nil
			}
			return "", errors.New("not found")
		},
		RunCommand: recordingRunner(&calls, nil, nil),
	})
	caps := host.Capabilities()
	if !caps.OSC || caps.ManualTitleBehavior != ManualTitlePinned {
		t.Fatalf("unexpected warp capabilities: %+v", caps)
	}
	if caps.ManualTitleReset != ManualTitleResetAvailable || caps.ResetScope != ResetScopeActiveTab {
		t.Fatalf("reset capability = %+v, want available/active_tab", caps)
	}
	resetter, ok := host.(ManualTitleResetter)
	if !ok {
		t.Fatal("warp host does not implement ManualTitleResetter")
	}
	if err := resetter.ResetManualTitle(context.Background()); err != nil {
		t.Fatalf("ResetManualTitle: %v", err)
	}
	want := []runCall{{name: "/fake/warpctrl", args: []string{"tab", "reset-name"}}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %#v, want %#v", calls, want)
	}
}

func TestWarpResetRequiresSetup(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{
		"HOME":         home,
		"TERM_PROGRAM": "WarpTerminal",
	}
	host := Detect(env, Deps{GOOS: "linux"})
	caps := host.Capabilities()
	if caps.ManualTitleReset != ManualTitleResetRequiresSetup {
		t.Fatalf("ManualTitleReset = %q, want requires_setup", caps.ManualTitleReset)
	}
	if caps.ResetHint == "" {
		t.Fatal("reset hint should explain how to clear a pinned Warp title")
	}
	resetter, ok := host.(ManualTitleResetter)
	if !ok {
		t.Fatal("warp host should expose ResetManualTitle as a best-effort operation")
	}
	if err := resetter.ResetManualTitle(context.Background()); !errors.Is(err, ErrManualTitleResetRequiresSetup) {
		t.Fatalf("ResetManualTitle error = %v, want ErrManualTitleResetRequiresSetup", err)
	}
}

func TestKittyManualTitleCapabilityAndReset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := map[string]string{
		"KITTY_WINDOW_ID": "9",
		"KITTY_LISTEN_ON": "unix:/tmp/kitty.sock",
		"TERM":            "xterm-kitty",
	}
	var calls []runCall
	host := Detect(env, Deps{
		LookPath: func(name string) (string, error) {
			if name == "kitten" {
				return "/fake/kitten", nil
			}
			return "", errors.New("not found")
		},
		RunCommand: recordingRunner(&calls, nil, nil),
	})
	caps := host.Capabilities()
	if caps.ManualTitleBehavior != ManualTitlePinned {
		t.Fatalf("ManualTitleBehavior = %q, want pinned", caps.ManualTitleBehavior)
	}
	if caps.ManualTitleReset != ManualTitleResetAvailable || caps.ResetScope != ResetScopeSession {
		t.Fatalf("reset capability = %+v, want available/session", caps)
	}
	resetter, ok := host.(ManualTitleResetter)
	if !ok {
		t.Fatal("kitty host does not implement ManualTitleResetter")
	}
	if err := resetter.ResetManualTitle(context.Background()); err != nil {
		t.Fatalf("ResetManualTitle: %v", err)
	}
	want := []runCall{{name: "/fake/kitten", args: []string{"@", "set-tab-title"}}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %#v, want %#v", calls, want)
	}
}

func TestKittyResetRequiresSetupWithoutRemoteControl(t *testing.T) {
	host := Detect(map[string]string{
		"HOME":            t.TempDir(),
		"KITTY_WINDOW_ID": "9",
		"TERM":            "xterm-kitty",
	}, Deps{GOOS: "linux"})
	caps := host.Capabilities()
	if caps.ManualTitleReset != ManualTitleResetRequiresSetup {
		t.Fatalf("ManualTitleReset = %q, want requires_setup", caps.ManualTitleReset)
	}
}

func TestGenericHostHasNoManualReset(t *testing.T) {
	host := Detect(map[string]string{"TERM_PROGRAM": "unknown-terminal"}, Deps{GOOS: "linux"})
	if _, ok := host.(ManualTitleResetter); ok {
		t.Fatal("generic host must not implement ManualTitleResetter")
	}
}

func TestEnvFromEnviron(t *testing.T) {
	env := EnvFromEnviron([]string{"A=1", "B=x=y", "invalid", "=empty"})
	if env["A"] != "1" || env["B"] != "x=y" {
		t.Fatalf("unexpected env map: %#v", env)
	}
	if _, ok := env[""]; ok {
		t.Fatalf("empty key should be ignored: %#v", env)
	}
}

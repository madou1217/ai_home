// Package terminalhost identifies the terminal emulator hosting an aih
// process and exposes capability-gated controls beyond standard OSC 0/2
// title writes. Terminal-specific behavior lives in drivers; callers depend
// only on Host and optional capabilities.
package terminalhost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Kind names a terminal emulator family.
type Kind string

const (
	KindGeneric         Kind = "generic"
	KindWarp            Kind = "warp"
	KindITerm2          Kind = "iterm2"
	KindAppleTerminal   Kind = "apple-terminal"
	KindKitty           Kind = "kitty"
	KindWezTerm         Kind = "wezterm"
	KindGhostty         Kind = "ghostty"
	KindKonsole         Kind = "konsole"
	KindWindowsTerminal Kind = "windows-terminal"
)

// Identity identifies the host terminal and the current session within it.
type Identity struct {
	Kind      Kind
	Program   string
	SessionID string
}

// ManualTitleBehavior describes what happens when the user renames a tab or
// session manually in the terminal UI.
type ManualTitleBehavior string

const (
	ManualTitleUnknown     ManualTitleBehavior = "unknown"
	ManualTitleOverridable ManualTitleBehavior = "overridable"
	ManualTitlePinned      ManualTitleBehavior = "pinned"
)

// ManualTitleReset says whether the host can clear a manually pinned title.
type ManualTitleReset string

const (
	ManualTitleResetUnknown       ManualTitleReset = "unknown"
	ManualTitleResetUnsupported   ManualTitleReset = "unsupported"
	ManualTitleResetRequiresSetup ManualTitleReset = "requires_setup"
	ManualTitleResetAvailable     ManualTitleReset = "available"
)

// ResetScope tells callers when ResetManualTitle is safe to invoke.
type ResetScope string

const (
	ResetScopeUnknown ResetScope = ""
	// ResetScopeActiveTab means the reset addresses the currently active tab;
	// callers must only use it while this session's tab is in the foreground.
	ResetScopeActiveTab ResetScope = "active_tab"
	// ResetScopeSession means the terminal API targets this session directly.
	ResetScopeSession ResetScope = "session"
)

// Capabilities is the title-update contract for a host terminal.
type Capabilities struct {
	OSC                 bool
	ManualTitleBehavior ManualTitleBehavior
	ManualTitleReset    ManualTitleReset
	ResetScope          ResetScope
	ResetHint           string
}

// Host is the minimal terminal abstraction: identify the host and report what
// title operations it supports.
type Host interface {
	Identity() Identity
	Capabilities() Capabilities
}

// ManualTitleResetter is implemented by hosts that can clear a manually
// pinned title. Callers should check Capabilities before invoking it.
type ManualTitleResetter interface {
	ResetManualTitle(ctx context.Context) error
}

var (
	ErrManualTitleResetUnsupported   = errors.New("terminal manual title reset is not supported")
	ErrManualTitleResetRequiresSetup = errors.New("terminal manual title reset requires setup")
)

// Deps contains the OS boundaries used by terminal drivers. Zero values use
// production defaults; tests inject fakes through these fields.
type Deps struct {
	GOOS        string
	LookPath    func(string) (string, error)
	RunCommand  func(ctx context.Context, name string, args ...string) ([]byte, error)
	ReadDir     func(string) ([]os.DirEntry, error)
	UserHomeDir func() (string, error)
}

func (d Deps) withDefaults() Deps {
	if d.GOOS == "" {
		d.GOOS = runtime.GOOS
	}
	if d.LookPath == nil {
		d.LookPath = exec.LookPath
	}
	if d.RunCommand == nil {
		d.RunCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	if d.ReadDir == nil {
		d.ReadDir = os.ReadDir
	}
	if d.UserHomeDir == nil {
		d.UserHomeDir = os.UserHomeDir
	}
	return d
}

// EnvFromEnviron converts os.Environ() output into a lookup map.
func EnvFromEnviron(environ []string) map[string]string {
	env := make(map[string]string, len(environ))
	for _, item := range environ {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" {
			continue
		}
		env[key] = value
	}
	return env
}

func envValue(env map[string]string, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(env[name]); value != "" {
			return value
		}
	}
	return ""
}

type profileHost struct {
	identity     Identity
	capabilities Capabilities
}

func (h profileHost) Identity() Identity         { return h.identity }
func (h profileHost) Capabilities() Capabilities { return h.capabilities }

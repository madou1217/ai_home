package terminalhost

import "strings"

// Driver detects one terminal family and builds its Host adapter. Adding a
// terminal means adding a Driver to defaultDrivers rather than branching in
// callers or title renderers.
type Driver interface {
	Detect(env map[string]string) (Identity, bool)
	Open(env map[string]string, identity Identity, deps Deps) Host
}

var defaultDrivers = []Driver{
	warpDriver{},
	kittyDriver{},
	iterm2Driver{},
	appleTerminalDriver{},
	weztermDriver{},
	ghosttyDriver{},
	konsoleDriver{},
	windowsTerminalDriver{},
}

// Detect resolves the current host terminal from its environment.
func Detect(env map[string]string, deps Deps) Host {
	if env == nil {
		env = map[string]string{}
	}
	deps = deps.withDefaults()
	for _, driver := range defaultDrivers {
		if identity, ok := driver.Detect(env); ok {
			return driver.Open(env, identity, deps)
		}
	}
	return profileHost{
		identity: Identity{Kind: KindGeneric, Program: strings.TrimSpace(env["TERM_PROGRAM"])},
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitleUnknown,
			ManualTitleReset:    ManualTitleResetUnknown,
		},
	}
}

type iterm2Driver struct{}

func (iterm2Driver) Detect(env map[string]string) (Identity, bool) {
	program := strings.ToLower(strings.TrimSpace(env["TERM_PROGRAM"]))
	lcTerminal := strings.ToLower(strings.TrimSpace(env["LC_TERMINAL"]))
	if program != "iterm.app" && lcTerminal != "iterm2" && envValue(env, "ITERM_SESSION_ID") == "" {
		return Identity{}, false
	}
	return Identity{Kind: KindITerm2, Program: strings.TrimSpace(env["TERM_PROGRAM"]), SessionID: envValue(env, "ITERM_SESSION_ID")}, true
}

func (iterm2Driver) Open(_ map[string]string, identity Identity, _ Deps) Host {
	return profileHost{
		identity: identity,
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitlePinned,
			ManualTitleReset:    ManualTitleResetUnknown,
			ResetHint:           "iTerm2 manual tab/session titles can block title sequences; clear the override in iTerm2 or use its Python API.",
		},
	}
}

type appleTerminalDriver struct{}

func (appleTerminalDriver) Detect(env map[string]string) (Identity, bool) {
	if strings.ToLower(strings.TrimSpace(env["TERM_PROGRAM"])) != "apple_terminal" {
		return Identity{}, false
	}
	return Identity{Kind: KindAppleTerminal, Program: strings.TrimSpace(env["TERM_PROGRAM"])}, true
}

func (appleTerminalDriver) Open(_ map[string]string, identity Identity, _ Deps) Host {
	return profileHost{
		identity: identity,
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitleUnknown,
			ManualTitleReset:    ManualTitleResetUnknown,
		},
	}
}

type weztermDriver struct{}

func (weztermDriver) Detect(env map[string]string) (Identity, bool) {
	program := strings.ToLower(strings.TrimSpace(env["TERM_PROGRAM"]))
	if envValue(env, "WEZTERM_PANE") == "" && program != "wezterm" {
		return Identity{}, false
	}
	return Identity{Kind: KindWezTerm, Program: strings.TrimSpace(env["TERM_PROGRAM"]), SessionID: envValue(env, "WEZTERM_PANE")}, true
}

func (weztermDriver) Open(_ map[string]string, identity Identity, _ Deps) Host {
	return profileHost{
		identity: identity,
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitleUnknown,
			ManualTitleReset:    ManualTitleResetUnknown,
			ResetHint:           "wezterm cli set-tab-title --pane-id <WEZTERM_PANE> can set an explicit tab title.",
		},
	}
}

type ghosttyDriver struct{}

func (ghosttyDriver) Detect(env map[string]string) (Identity, bool) {
	program := strings.ToLower(strings.TrimSpace(env["TERM_PROGRAM"]))
	term := strings.ToLower(strings.TrimSpace(env["TERM"]))
	if program != "ghostty" && term != "xterm-ghostty" && envValue(env, "GHOSTTY_RESOURCES_DIR") == "" {
		return Identity{}, false
	}
	return Identity{Kind: KindGhostty, Program: strings.TrimSpace(env["TERM_PROGRAM"])}, true
}

func (ghosttyDriver) Open(_ map[string]string, identity Identity, _ Deps) Host {
	return profileHost{
		identity: identity,
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitleUnknown,
			ManualTitleReset:    ManualTitleResetUnknown,
		},
	}
}

type konsoleDriver struct{}

func (konsoleDriver) Detect(env map[string]string) (Identity, bool) {
	if envValue(env, "KONSOLE_DBUS_SESSION", "KONSOLE_DBUS_SERVICE", "KONSOLE_VERSION") == "" {
		return Identity{}, false
	}
	return Identity{Kind: KindKonsole, Program: strings.TrimSpace(env["TERM_PROGRAM"]), SessionID: envValue(env, "KONSOLE_DBUS_SESSION")}, true
}

func (konsoleDriver) Open(_ map[string]string, identity Identity, _ Deps) Host {
	return profileHost{
		identity: identity,
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitleUnknown,
			ManualTitleReset:    ManualTitleResetUnknown,
		},
	}
}

type windowsTerminalDriver struct{}

func (windowsTerminalDriver) Detect(env map[string]string) (Identity, bool) {
	if envValue(env, "WT_SESSION", "WT_PROFILE_ID", "WtProfileId") == "" {
		return Identity{}, false
	}
	return Identity{Kind: KindWindowsTerminal, Program: strings.TrimSpace(env["TERM_PROGRAM"]), SessionID: envValue(env, "WT_SESSION")}, true
}

func (windowsTerminalDriver) Open(_ map[string]string, identity Identity, _ Deps) Host {
	return profileHost{
		identity: identity,
		capabilities: Capabilities{
			OSC:                 true,
			ManualTitleBehavior: ManualTitleUnknown,
			ManualTitleReset:    ManualTitleResetUnknown,
			ResetHint:           "Windows Terminal profiles with suppressApplicationTitle=true ignore application title updates.",
		},
	}
}

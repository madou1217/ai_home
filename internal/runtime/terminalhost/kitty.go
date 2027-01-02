package terminalhost

import (
	"context"
	"fmt"
	"strings"
)

type kittyDriver struct{}

func (kittyDriver) Detect(env map[string]string) (Identity, bool) {
	term := strings.ToLower(strings.TrimSpace(env["TERM"]))
	program := strings.ToLower(strings.TrimSpace(env["TERM_PROGRAM"]))
	if envValue(env, "KITTY_WINDOW_ID", "KITTY_LISTEN_ON") == "" && term != "xterm-kitty" && program != "kitty" {
		return Identity{}, false
	}
	return Identity{Kind: KindKitty, Program: strings.TrimSpace(env["TERM_PROGRAM"]), SessionID: envValue(env, "KITTY_WINDOW_ID")}, true
}

func (kittyDriver) Open(env map[string]string, identity Identity, deps Deps) Host {
	return &kittyHost{identity: identity, env: env, deps: deps}
}

type kittyHost struct {
	identity Identity
	env      map[string]string
	deps     Deps
}

func (h *kittyHost) Identity() Identity { return h.identity }

func (h *kittyHost) Capabilities() Capabilities {
	caps := Capabilities{
		OSC:                 true,
		ManualTitleBehavior: ManualTitlePinned,
		ManualTitleReset:    ManualTitleResetRequiresSetup,
		ResetScope:          ResetScopeSession,
		ResetHint:           "Enable kitty remote control (allow_remote_control/listen_on) and make kitten available so aih can clear the manual tab title with kitten @ set-tab-title.",
	}
	if _, ok := h.controlCommand(); ok {
		caps.ManualTitleReset = ManualTitleResetAvailable
		caps.ResetHint = "kitty manual tab rename is cleared with kitten @ set-tab-title."
	}
	return caps
}

func (h *kittyHost) ResetManualTitle(ctx context.Context) error {
	command, ok := h.controlCommand()
	if !ok {
		return fmt.Errorf("%w: enable kitty remote control and make kitten available", ErrManualTitleResetRequiresSetup)
	}
	args := append(append([]string{}, command.prefix...), "set-tab-title")
	output, err := h.deps.RunCommand(ctx, command.path, args...)
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return fmt.Errorf("kitty set-tab-title: %w: %s", err, detail)
		}
		return fmt.Errorf("kitty set-tab-title: %w", err)
	}
	return nil
}

func (h *kittyHost) controlCommand() (controlCommand, bool) {
	if envValue(h.env, "KITTY_LISTEN_ON") == "" {
		return controlCommand{}, false
	}
	for _, name := range []string{"kitten", "kitty"} {
		if path, err := h.deps.LookPath(name); err == nil && strings.TrimSpace(path) != "" {
			return controlCommand{path: strings.TrimSpace(path), prefix: []string{"@"}}, true
		}
	}
	return controlCommand{}, false
}

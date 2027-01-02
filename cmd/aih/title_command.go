package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/terminalhost"
)

const terminalTitleCommandUsage = "Usage:\n  aih title [status|reset]\n\nInspect the host terminal and whether it supports programmatic title updates,\nor clear a manual tab-title override when the terminal exposes an API for it.\n"

func runTitleCommand(ctx context.Context, args []string, runtime commandRuntime) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "help", "--help", "-h":
		_, _ = fmt.Fprint(runtime.stdout, terminalTitleCommandUsage)
		return nil
	case "status":
		if len(args) != 1 {
			return errInvalidCommand
		}
		return writeTerminalTitleStatus(runtime)
	case "reset":
		if len(args) != 1 {
			return errInvalidCommand
		}
		return resetTerminalTitleCommand(ctx, runtime)
	default:
		return errInvalidCommand
	}
}

func writeTerminalTitleStatus(runtime commandRuntime) error {
	host := terminalhost.Detect(terminalhost.EnvFromEnviron(os.Environ()), terminalhost.Deps{})
	identity := host.Identity()
	capabilities := host.Capabilities()
	_, _ = fmt.Fprintf(runtime.stdout, "terminal: %s\n", identity.Kind)
	if identity.Program != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "program: %s\n", identity.Program)
	}
	if identity.SessionID != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "session: %s\n", identity.SessionID)
	}
	_, _ = fmt.Fprintf(runtime.stdout, "osc-title: %t\n", capabilities.OSC)
	_, _ = fmt.Fprintf(runtime.stdout, "manual-title: %s\n", capabilities.ManualTitleBehavior)
	_, _ = fmt.Fprintf(runtime.stdout, "manual-reset: %s\n", capabilities.ManualTitleReset)
	if capabilities.ResetScope != terminalhost.ResetScopeUnknown {
		_, _ = fmt.Fprintf(runtime.stdout, "reset-scope: %s\n", capabilities.ResetScope)
	}
	if capabilities.ResetHint != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "hint: %s\n", capabilities.ResetHint)
	}
	return nil
}

func resetTerminalTitleCommand(ctx context.Context, runtime commandRuntime) error {
	host := terminalhost.Detect(terminalhost.EnvFromEnviron(os.Environ()), terminalhost.Deps{})
	capabilities := host.Capabilities()
	if capabilities.ManualTitleReset != terminalhost.ManualTitleResetAvailable {
		if capabilities.ResetHint != "" {
			_, _ = fmt.Fprintln(runtime.stderr, capabilities.ResetHint)
		}
		return cliExitCode{code: 1}
	}
	resetter, ok := host.(terminalhost.ManualTitleResetter)
	if !ok {
		if capabilities.ResetHint != "" {
			_, _ = fmt.Fprintln(runtime.stderr, capabilities.ResetHint)
		}
		return cliExitCode{code: 1}
	}
	resetCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := resetter.ResetManualTitle(resetCtx); err != nil {
		_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
		return cliExitCode{code: 1}
	}
	_, _ = fmt.Fprintln(runtime.stdout, "terminal title override cleared")
	return nil
}

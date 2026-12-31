package main

import (
	"strings"

	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/internal/runtime/nativeterminal"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// applyCommandTerminalTitle sets the outer terminal title to the actual command
// being run (for example "aih ss" instead of the shell's bare "aih"). Commands
// that enter an interactive provider/harness session are skipped because those
// sessions already emit session title events and run their own title carousel.
func applyCommandTerminalTitle(args []string, runtime commandRuntime) {
	if !providerTerminalTitleEnabled(runtime) || !shouldWriteCommandTitle(args) {
		return
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "aih")
	for _, arg := range args {
		if cleaned := terminaltitle.Clean(arg, terminaltitle.MaxFrameRunes); cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	terminaltitle.Write(runtime.stdout, strings.Join(parts, " "))
}

var providerManagementTitleVerbs = map[string]bool{
	"export": true, "import": true, "delete": true, "deleteall": true, "delete-all": true,
	"detect": true, "usage": true, "stats": true, "--usage": true, "ls": true,
	"set-default": true, "unset-default": true, "home": true, "policy": true,
	"auto-switch": true, "history-scope": true, "effort": true, "model": true,
	"gateway-auth": true, "set-mobile": true, "unset-mobile": true, "terminal-icon": true,
	"terminal-icons": true, "takeover": true, "version": true,
}

func shouldWriteCommandTitle(args []string) bool {
	if len(args) == 0 || commandHasMachineOutput(args) {
		return false
	}
	first := strings.ToLower(strings.TrimSpace(args[0]))
	if first == "" || strings.HasPrefix(first, "__") || isRootHelp(first) {
		return false
	}
	// native terminal supervision owns its own title renderer; top-level resume
	// enters a session and delegates to provider session titles.
	if first == nativeterminal.Command || first == "resume" {
		return false
	}
	if _, external := harnesses.Get(first); external {
		return false
	}
	if first == "harness" {
		if len(args) >= 2 {
			sub := strings.ToLower(strings.TrimSpace(args[1]))
			if sub != "" && !strings.HasPrefix(sub, "-") && sub != "help" {
				return false
			}
		}
		return true
	}
	if isRegisteredProvider(first) {
		rest := args[1:]
		if hasNonSessionLaunchToken(rest) {
			return true
		}
		for i := 0; i < len(rest) && i < 2; i++ {
			if providerManagementTitleVerbs[strings.ToLower(strings.TrimSpace(rest[i]))] {
				return true
			}
		}
		return false
	}
	// Numeric shorthand (aih <cliAccountID> ...) launches a provider session.
	if isNumericToken(first) {
		return false
	}
	return true
}

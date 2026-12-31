package main

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/terminalhost"
)

// announceTerminalCLIAgent tells capable hosts which provider owns this pane.
// Warp uses this to keep the provider icon on sessions reattached via aih ss,
// where the typed command line no longer names the provider.
func announceTerminalCLIAgent(out io.Writer, identity terminalhost.CLIAgentIdentity) {
	if out == nil {
		return
	}
	host := terminalhost.Detect(terminalhost.EnvFromEnviron(os.Environ()), terminalhost.Deps{})
	announcer, ok := host.(terminalhost.CLIAgentAnnouncer)
	if !ok {
		return
	}
	_ = announcer.AnnounceCLIAgent(out, identity)
}

// resetManualTerminalTitle asks the host terminal to clear a manually pinned
// title before OSC 0/2 updates begin. Active-tab reset is only attempted from
// the foreground launcher; session-scoped resets are safe inside the renderer.
func resetManualTerminalTitle(ctx context.Context, allowActiveTab bool) {
	host := terminalhost.Detect(terminalhost.EnvFromEnviron(os.Environ()), terminalhost.Deps{})
	caps := host.Capabilities()
	if caps.ManualTitleReset != terminalhost.ManualTitleResetAvailable {
		return
	}
	if caps.ResetScope == terminalhost.ResetScopeActiveTab && !allowActiveTab {
		return
	}
	resetter, ok := host.(terminalhost.ManualTitleResetter)
	if !ok {
		return
	}
	resetCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	_ = resetter.ResetManualTitle(resetCtx)
}

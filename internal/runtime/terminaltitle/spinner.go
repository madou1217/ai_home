package terminaltitle

import (
	"runtime"
	"strings"
	"time"
)

// SpinnerInterval matches the historical terminal-title busy spinner cadence
// (120ms per frame, see the original terminal-title composer).
const SpinnerInterval = 120 * time.Millisecond

var spinnerFrames = resolveSpinnerFrames()

func resolveSpinnerFrames() []string {
	if runtime.GOOS == "windows" {
		return []string{"|", "/", "-", "\\"}
	}
	return []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
}

// SpinnerFrame returns the busy spinner glyph for an animation index.
func SpinnerFrame(index int) string {
	if len(spinnerFrames) == 0 {
		return ""
	}
	if index < 0 {
		index = -index
	}
	return spinnerFrames[index%len(spinnerFrames)]
}

// Working reports whether ctx describes an in-flight turn that should animate
// the busy spinner. Waiting questions and terminal failure states keep their
// own attention frames instead of a spinner; a completed turn only keeps
// working while live activity or subagents are still running.
func Working(ctx Context) bool {
	if strings.TrimSpace(ctx.Question) != "" {
		return false
	}
	activity := strings.TrimSpace(ctx.Activity)
	switch strings.ToLower(strings.TrimSpace(ctx.TurnState)) {
	case "working":
		return true
	case "waiting", "failed", "interrupted", "closed":
		return false
	case "completed":
		return activity != "" || ctx.SubagentsRunning > 0
	default:
		return activity != "" || ctx.SubagentsRunning > 0
	}
}

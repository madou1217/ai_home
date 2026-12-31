package terminaltitle

import (
	"runtime"
	"strings"
)

// The thinking animation uses a four-phase moon rotation instead of the
// ten-frame Braille dot spinner and advances on the same 120ms tick.
var thinkingFrames = resolveThinkingFrames()

func resolveThinkingFrames() []string {
	if runtime.GOOS == "windows" {
		return []string{"o", "O", "o", "."}
	}
	return []string{"◐", "◓", "◑", "◒"}
}

// ThinkingFrame returns the thinking animation glyph for an index.
func ThinkingFrame(index int) string {
	if len(thinkingFrames) == 0 {
		return ""
	}
	if index < 0 {
		index = -index
	}
	return thinkingFrames[index%len(thinkingFrames)]
}

// The command/shell animation is a terminal prompt with a pulsing block
// cursor, so a running command reads instantly as "terminal is executing" and
// pulses on the same 120ms tick as the other working animations.
var shellFrames = resolveShellFrames()

func resolveShellFrames() []string {
	if runtime.GOOS == "windows" {
		return []string{">#", ">+", ">-", ">."}
	}
	return []string{"❯█", "❯▓", "❯▒", "❯░"}
}

// ShellFrame returns the command-running animation glyph for an index.
func ShellFrame(index int) string {
	if len(shellFrames) == 0 {
		return ""
	}
	if index < 0 {
		index = -index
	}
	return shellFrames[index%len(shellFrames)]
}

// Waiting for the model response pulses a single beacon dot.
func WaitingFrame(index int) string {
	return activityFrameAt(waitingFrames, index)
}

// Model streaming breathes a signal-level bar while tokens arrive.
func StreamingFrame(index int) string {
	return activityFrameAt(streamingFrames, index)
}

// Compacting context sweeps quadrants around a square while packing.
func CompactingFrame(index int) string {
	return activityFrameAt(compactingFrames, index)
}

var (
	waitingFrames    = resolveWaitingFrames()
	streamingFrames  = resolveStreamingFrames()
	compactingFrames = resolveCompactingFrames()
)

func resolveWaitingFrames() []string {
	if runtime.GOOS == "windows" {
		return []string{".", "o", "O", "o"}
	}
	return []string{"·", "•", "●", "•"}
}

func resolveStreamingFrames() []string {
	if runtime.GOOS == "windows" {
		return []string{"_", "=", "#", "="}
	}
	return []string{"▁", "▄", "▇", "▄"}
}

func resolveCompactingFrames() []string {
	if runtime.GOOS == "windows" {
		return []string{"[#]", "[=]", "[-]", "[=]"}
	}
	return []string{"◰", "◳", "◲", "◱"}
}

func activityFrameAt(frames []string, index int) string {
	if len(frames) == 0 {
		return ""
	}
	if index < 0 {
		index = -index
	}
	return frames[index%len(frames)]
}

// ActivityVisualKind normalizes a provider activity kind into the visual
// family: "thinking" (reasoning), "waiting" (awaiting model response),
// "streaming" (model output), "compacting" (context compaction), "shell"
// (animated command prompt), "tool" (semantic icon) or "working" (default busy
// spinner). Empty kinds are inferred from the activity text so older callers
// and tests remain provider-agnostic.
func ActivityVisualKind(kind, text string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "thinking", "reasoning":
		return "thinking"
	case "waiting", "model_requesting":
		return "waiting"
	case "streaming", "model_streaming":
		return "streaming"
	case "compacting":
		return "compacting"
	case "shell":
		return "shell"
	case "tool":
		name, _, _ := strings.Cut(strings.TrimSpace(text), " · ")
		if isShellToolName(name) {
			return "shell"
		}
		return "tool"
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "working"
	}
	for _, state := range []struct{ prefix, visual string }{
		{"思考中", "thinking"},
		{"等待模型响应", "waiting"},
		{"模型输出中", "streaming"},
		{"压缩上下文中", "compacting"},
	} {
		if text == state.prefix || strings.HasPrefix(text, state.prefix+" ") {
			return state.visual
		}
	}
	name, _, _ := strings.Cut(text, " · ")
	if isShellToolName(name) {
		return "shell"
	}
	if _, ok := toolIconForName(name); ok {
		return "tool"
	}
	if strings.Contains(text, " · ") {
		return "tool"
	}
	// Reasoning summaries have no tool separator; without an explicit kind
	// treat them as thinking so they still get the thinking animation.
	return "thinking"
}

// ActivityText renders the activity label with its semantic icon applied.
// Known tool names are replaced by their icon; shell activity strips the tool
// name and lets the rotator prepend its animated prompt cursor; thinking and
// default activity text stays raw because its leading animated glyph is added
// by the rotator.
func ActivityText(kind, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	visual := ActivityVisualKind(kind, text)
	if visual != "tool" && visual != "shell" {
		return text
	}
	name, detail, hasDetail := strings.Cut(text, " · ")
	name = strings.TrimSpace(name)
	detail = strings.TrimSpace(detail)
	if visual == "shell" {
		if hasDetail && detail != "" {
			return detail
		}
		return name
	}
	icon, ok := toolIconForName(name)
	if !ok {
		return "◇ " + text
	}
	if hasDetail && detail != "" {
		return icon + " " + detail
	}
	return icon + " " + name
}

// ActivityAnimates reports whether the rendered activity segment changes
// between animation frames. Tool activities carry a static semantic icon.
func ActivityAnimates(kind, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	return ActivityVisualKind(kind, text) != "tool"
}

// ActivityFrame renders the activity segment for an animation frame index using
// the same visual rules as the terminal title. It is shared by the title
// rotator and the tmux statusline so both animate in lockstep.
func ActivityFrame(kind, text string, frame int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	switch ActivityVisualKind(kind, text) {
	case "thinking":
		return ThinkingFrame(frame) + " " + ActivityText(kind, text)
	case "waiting":
		return WaitingFrame(frame) + " " + ActivityText(kind, text)
	case "streaming":
		return StreamingFrame(frame) + " " + ActivityText(kind, text)
	case "compacting":
		return CompactingFrame(frame) + " " + ActivityText(kind, text)
	case "shell":
		return ShellFrame(frame) + " " + ActivityText(kind, text)
	case "tool":
		return ActivityText(kind, text)
	default:
		return SpinnerFrame(frame) + " " + ActivityText(kind, text)
	}
}

// ActivityStatic renders the non-animated activity segment for one-shot views
// such as templates, using the first animation frame.
func ActivityStatic(kind, text string) string {
	return ActivityFrame(kind, text, 0)
}

func isShellToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell", "terminal", "repl", "exec_command", "run_command", "powershell", "pwsh", "cmd", "sh", "zsh":
		return true
	}
	return false
}

// toolIconForName maps provider tool names to a compact terminal-safe glyph.
// Shell tools are animated separately; only remaining names with a clear
// semantic icon are replaced, and unknown tools keep their label after a
// generic diamond marker.
func toolIconForName(name string) (icon string, ok bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if isShellToolName(name) {
		return "", false
	}
	switch name {
	case "read", "read_file", "view", "view_file", "view_image", "open_file":
		return "▤", true
	case "edit", "write", "write_file", "edit_file", "multiedit", "str_replace_editor", "apply_patch", "notebookedit", "patch":
		return "✎", true
	case "grep", "glob", "grep_search", "find", "find_files", "search", "search_files":
		return "⌕", true
	case "webfetch", "websearch", "web_search", "fetch", "open_url", "http":
		return "↗", true
	case "task", "agent", "subagent", "spawn_agent":
		return "↳", true
	case "todowrite", "update_plan", "plan", "todo":
		return "☰", true
	case "askuserquestion", "ask_user_question", "request_user_input", "requestuserinput",
		"ask_followup_question", "askfollowupquestion", "askquestion", "ask_question":
		return "?", true
	default:
		return "", false
	}
}

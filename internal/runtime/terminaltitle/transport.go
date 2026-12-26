package terminaltitle

import (
	"io"
	"os"

	"golang.org/x/term"
)

// IsTerminal reports whether the writer is a real terminal. Non-interactive
// output (pipes, redirected logs, tests) must not receive OSC sequences.
func IsTerminal(w io.Writer) bool {
	file, ok := w.(interface{ Fd() uintptr })
	if !ok || file == nil {
		return false
	}
	return term.IsTerminal(int(file.Fd()))
}

// Sequence renders an OSC 0 title change. Empty text yields an empty string.
func Sequence(text string) string {
	cleaned := Clean(text, MaxFrameRunes)
	if cleaned == "" {
		return ""
	}
	return "\x1b]0;" + cleaned + "\x07"
}

// Write emits the OSC 0 sequence. It reports whether anything was written.
func Write(w io.Writer, text string) bool {
	if w == nil {
		return false
	}
	sequence := Sequence(text)
	if sequence == "" {
		return false
	}
	_, err := io.WriteString(w, sequence)
	return err == nil
}

// StdoutTerminal is the common production check.
func StdoutTerminal() bool { return IsTerminal(os.Stdout) }

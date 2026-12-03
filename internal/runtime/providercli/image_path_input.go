package providercli

import "strings"

// bracketedImagePathInput is the verified AGY, Codex, Claude, Gemini and OpenCode interactive
// file-drop contract. It never appends Enter or submits a prompt.
type bracketedImagePathInput struct{}

func (bracketedImagePathInput) EncodeImagePath(path string) ([]byte, bool) {
	if path == "" || strings.ContainsAny(path, " \t\r\n\x1b'\"\\") {
		return nil, false
	}
	return []byte("\x1b[200~" + path + "\x1b[201~"), true
}

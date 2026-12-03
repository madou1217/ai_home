package providercli

import "strings"

// agyClipboardDecision preserves the verified Phase 1 condition. The actual
// host environment is deliberately distinct from the account projection.
func agyClipboardDecision(facts attachmentInputFacts) (attachmentInputMode, string) {
	if facts.hostSSH && facts.sshFrames && (facts.platform == "darwin" || facts.platform == "linux") {
		return attachmentInputSSHFrames, "explicit_ssh_frame_transport"
	}
	if facts.platform != "darwin" {
		return attachmentInputPassthrough, "platform_not_verified"
	}
	if facts.hostSSH {
		return attachmentInputPassthrough, "remote_clipboard_transport_required"
	}
	if !facts.childSSH {
		return attachmentInputPassthrough, "native_clipboard_preferred"
	}
	return attachmentInputBridge, "projected_ssh_environment"
}

// agyImageInput implements the verified AGY native file-drop contract. Other
// providers may register their own adapter without altering PTY lifecycle or
// the shared clipboard/attachment implementation.
type agyImageInput struct{}

func (agyImageInput) EncodeImagePath(path string) ([]byte, bool) {
	if path == "" || strings.ContainsAny(path, " \t\r\n\x1b'\"\\") {
		return nil, false
	}
	return []byte("\x1b[200~" + path + "\x1b[201~"), true
}

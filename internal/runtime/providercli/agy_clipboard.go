package providercli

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

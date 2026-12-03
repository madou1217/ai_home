package providercli

// Preserve the provider native local image paste. Only negotiated SSH explicitly
// opts in to materialization and the verified interactive path-drop contract.
func nativeClipboardDecision(facts attachmentInputFacts) (attachmentInputMode, string) {
	if facts.hostSSH && facts.sshFrames && (facts.platform == "darwin" || facts.platform == "linux") {
		return attachmentInputSSHFrames, "explicit_ssh_frame_transport"
	}
	return attachmentInputPassthrough, "native_clipboard_preferred"
}

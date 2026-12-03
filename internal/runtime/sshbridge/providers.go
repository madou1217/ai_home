package sshbridge

// SupportsNegotiatedProvider lists the verified interactive image input
// contracts exposed by the explicit SSH modes. Native local paste is separate.
func SupportsNegotiatedProvider(provider string) bool {
	switch provider {
	case "agy", "codex", "claude", "gemini", "opencode":
		return true
	default:
		return false
	}
}

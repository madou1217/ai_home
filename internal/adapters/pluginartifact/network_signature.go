package pluginartifact

// RequiresTrustedNetworkSignature applies to network capabilities regardless of
// the manifest's vendor or the caller's optional signature preference.
func RequiresTrustedNetworkSignature(manifest map[string]any) bool {
	items, _ := manifest["contributes"].([]any)
	for _, item := range items {
		contribution, _ := item.(map[string]any)
		capability, _ := contribution["capability"].(string)
		if capability == "network.connector" || capability == "network.transport" {
			return true
		}
	}
	return false
}

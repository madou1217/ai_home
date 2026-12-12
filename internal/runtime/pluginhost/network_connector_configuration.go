package pluginhost

import (
	"net/url"
	"strings"
)

// Configuration is an authenticated, explicit projection, never a raw state map.
// Secret presence is exposed separately; values must be declared in the schema.
type NetworkConnectorConfiguration struct {
	Values           map[string]string `json:"values,omitempty"`
	ConfiguredFields []string          `json:"configuredFields,omitempty"`
	Complete         bool              `json:"complete"`
	PendingApply     bool              `json:"pendingApply"`
}

func sanitizeConnectorConfiguration(value *NetworkConnectorConfiguration, config NetworkConnectorConfig) *NetworkConnectorConfiguration {
	if value == nil {
		return nil
	}
	schema, _ := config.Schema.(map[string]any)
	properties, _ := schema["properties"].(map[string]any)
	secrets := make(map[string]bool, len(config.SecretFields))
	for _, key := range config.SecretFields {
		secrets[key] = true
	}
	cleaned := &NetworkConnectorConfiguration{Values: make(map[string]string), Complete: value.Complete, PendingApply: value.PendingApply}
	seen := make(map[string]bool)
	for _, key := range value.ConfiguredFields {
		if _, declared := properties[key]; declared && !seen[key] && len(cleaned.ConfiguredFields) < 64 {
			cleaned.ConfiguredFields = append(cleaned.ConfiguredFields, key)
			seen[key] = true
		}
	}
	for key, text := range value.Values {
		if _, declared := properties[key]; !declared || secrets[key] || len(text) > 2048 || strings.ContainsAny(text, "\r\n\x00") {
			continue
		}
		lower := strings.ToLower(key)
		sensitive := false
		for _, marker := range []string{"private", "secret", "token", "password", "credential", "authkey", "preshared", "proxyurl"} {
			if key == "credentialsFile" && marker == "credential" {
				continue // A declared local file path is editable; its contents are never read here.
			}
			if strings.Contains(lower, marker) {
				sensitive = true
				break
			}
		}
		if sensitive {
			continue
		}
		if strings.Contains(text, "://") {
			parsed, err := url.Parse(text)
			if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
				continue
			}
		}
		cleaned.Values[key] = strings.TrimSpace(text)
	}
	return cleaned
}

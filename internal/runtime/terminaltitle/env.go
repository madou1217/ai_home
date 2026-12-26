package terminaltitle

import (
	"net/url"
	"strings"
)

// RuntimeUsageEnv is the historical runtime usage switch. Values are
// comma-separated key=value pairs.
const RuntimeUsageEnv = "AIH_RUNTIME_USAGE"

// EnvField reads one field from a comma-separated intent value.
func EnvField(raw, key string) string {
	for _, part := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(name) != key {
			continue
		}
		if decoded, err := url.PathUnescape(value); err == nil {
			return decoded
		}
		return value
	}
	return ""
}

// UsageTitleEnabled reports whether the user left title updates enabled.
func UsageTitleEnabled(raw string) bool {
	return strings.TrimSpace(EnvField(raw, "show")) != "0"
}

// IdentityTitleEnabled reports whether account identity frames were requested.
func IdentityTitleEnabled(raw string) bool {
	return strings.TrimSpace(EnvField(raw, "identity")) == "1"
}

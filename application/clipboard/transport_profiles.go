package clipboard

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Transport profiles are local references to separately authenticated Server
// profiles. Management keys never enter clipboard settings or WebUI responses.
func normalizeTransportProfiles(profiles map[string]string) (map[string]string, error) {
	result := make(map[string]string)
	if len(profiles) > 5 {
		return nil, fmt.Errorf("%w: too many transport profiles", ErrInvalidInput)
	}
	for kind, raw := range profiles {
		switch kind {
		case "tailscale", "ssh-tunnel", "server-relay", "fabric-relay", "rendezvous":
		default:
			return nil, fmt.Errorf("%w: transport profile kind %q is not supported", ErrInvalidInput, kind)
		}
		id := strings.TrimSpace(raw)
		if len(id) > 160 || strings.ContainsAny(id, "\r\n\x00") {
			return nil, fmt.Errorf("%w: invalid transport profile ID", ErrInvalidInput)
		}
		if id != "" {
			result[kind] = id
		}
	}
	return result, nil
}

func decodeTransportProfiles(raw string) map[string]string {
	var profiles map[string]string
	if json.Unmarshal([]byte(raw), &profiles) != nil {
		return nil
	}
	result, _ := normalizeTransportProfiles(profiles)
	return result
}

package modelcatalogsettings

import (
	"encoding/json"
	"errors"
	"github.com/madou1217/ai_home/core/inference"
)

// ParseRelayEfforts distinguishes inherit (null) from an explicit allowlist (including empty).
func ParseRelayEfforts(raw json.RawMessage) (*[]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, errors.New("invalid relay efforts")
	}
	seen := map[string]bool{}
	for _, value := range values {
		if !inference.ReasoningEffort(value).IsValid() || value == "" || seen[value] {
			return nil, errors.New("invalid relay effort")
		}
		seen[value] = true
	}
	return &values, nil
}

func normalizeRelayEfforts(value any) *[]string {
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	parsed, err := ParseRelayEfforts(raw)
	if err != nil {
		empty := []string{}
		return &empty
	}
	return parsed
}

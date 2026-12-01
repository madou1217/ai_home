package accountactivity

import "strings"

// normalizePluginParams rejects ambiguous inputs before resolving any accounts.
// Only an omitted selector or an explicitly empty array means "all accounts".
func normalizePluginParams(action Action, raw map[string]any) (map[string]any, string) {
	fields := make(map[string]ParamField, len(action.Params))
	for _, field := range action.Params {
		fields[field.Key] = field
	}
	for key := range raw {
		if _, ok := fields[key]; !ok {
			return nil, "activity_param_unknown:" + key
		}
	}
	result := make(map[string]any, len(raw))
	for _, field := range action.Params {
		value, present := raw[field.Key]
		if !present {
			if field.Required {
				return nil, "activity_param_required:" + field.Key
			}
			continue
		}
		invalid := "activity_param_value_invalid:" + field.Key
		switch field.Type {
		case "account-refs":
			var refs []string
			switch typed := value.(type) {
			case []string:
				refs = typed
			case []any:
				for _, item := range typed {
					ref, ok := item.(string)
					if !ok {
						return nil, invalid
					}
					refs = append(refs, ref)
				}
			default:
				return nil, invalid
			}
			if field.MaxItems > 0 && len(refs) > field.MaxItems {
				return nil, "activity_param_too_many:" + field.Key
			}
			for _, ref := range refs {
				if !accountRefPattern.MatchString(ref) {
					return nil, invalid
				}
			}
			if field.Required && len(refs) == 0 {
				return nil, "activity_param_required:" + field.Key
			}
			if len(refs) > 0 {
				result[field.Key] = normalizeAccountRefs(refs)
			}
		case "boolean":
			flag, ok := value.(bool)
			if !ok {
				return nil, invalid
			}
			result[field.Key] = flag
		case "enum", "string":
			text, ok := value.(string)
			if !ok {
				return nil, invalid
			}
			text = strings.TrimSpace(text)
			if text == "" {
				if field.Required {
					return nil, "activity_param_required:" + field.Key
				}
				continue
			}
			if len(text) > MaxParamStringLength {
				return nil, "activity_param_too_long:" + field.Key
			}
			if field.Type == "enum" && !containsString(enumValuesOf(field, action), text) {
				return nil, invalid
			}
			result[field.Key] = text
		default:
			return nil, "activity_param_type_unknown:" + field.Key
		}
	}
	return result, ""
}

package responses

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/madou1217/ai_home/core/inference"
)

// nativeForwardedEffort reads no input/response text and never rewrites the body.
// Duplicate, missing, mistyped or unknown metadata is deliberately not attributed.
func nativeForwardedEffort(payload []byte) string {
	reasoning := nativeEffortObjectField(payload, "reasoning")
	if len(reasoning) == 0 || len(reasoning) > 4096 {
		return ""
	}
	raw := nativeEffortObjectField(reasoning, "effort")
	if len(raw) < 2 || len(raw) > 32 {
		return ""
	}
	var effort string
	if json.Unmarshal(raw, &effort) != nil || !inference.ReasoningEffort(effort).IsValid() {
		return ""
	}
	return effort
}

// Read just one unambiguous object field. Unrelated values are skipped as tokens
// instead of retaining a second copy of the conversation/tool catalog.
func nativeEffortObjectField(payload []byte, field string) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil
	}
	var value json.RawMessage
	found := false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil
		}
		if key == field {
			if found || decoder.Decode(&value) != nil {
				return nil
			}
			found = true
		} else if !skipNativeEffortValue(decoder) {
			return nil
		}
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return nil
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil
	}
	return value
}

func skipNativeEffortValue(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	depth := 0
	if token == json.Delim('{') || token == json.Delim('[') {
		depth = 1
	}
	for depth > 0 {
		token, err = decoder.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
	return true
}

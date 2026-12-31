package portableaccount

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"
)

// CodexAuthDocument converts only provided credential fields into the official
// auth.json shape. It handles portable envelopes, official files and the flat
// persisted OAuth payload emitted by the public v1 export. It never derives
// missing identity or credentials; the native decoder still validates identity.
func CodexAuthDocument(raw json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if auth := fields["auth"]; len(auth) > 0 && !bytes.Equal(bytes.TrimSpace(auth), []byte("null")) {
		return auth, nil
	}
	if len(fields["tokens"]) > 0 || len(fields["OPENAI_API_KEY"]) > 0 {
		return raw, nil
	}
	tokens := map[string]json.RawMessage{}
	for _, key := range []string{"access_token", "id_token", "refresh_token"} {
		if value, ok := fields[key]; ok {
			tokens[key] = value
		}
	}
	if len(tokens) == 0 {
		return raw, nil
	}
	if id, ok := fields["explicit_account_id"]; ok {
		tokens["account_id"] = id
	}
	encodedTokens, err := json.Marshal(tokens)
	if err != nil {
		return nil, err
	}
	auth := map[string]json.RawMessage{"tokens": encodedTokens}
	if key, ok := fields["api_key"]; ok {
		auth["OPENAI_API_KEY"] = key
	}
	if refreshed, ok := fields["refreshed_at_ms"]; ok {
		var ms int64
		if json.Unmarshal(refreshed, &ms) != nil {
			var text string
			if json.Unmarshal(refreshed, &text) == nil {
				ms, _ = strconv.ParseInt(text, 10, 64)
			}
		}
		if ms > 0 {
			auth["last_refresh"], _ = json.Marshal(time.UnixMilli(ms).UTC().Format(time.RFC3339Nano))
		}
	}
	return json.Marshal(auth)
}

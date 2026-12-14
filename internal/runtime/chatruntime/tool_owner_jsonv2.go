//go:build go1.27 && goexperiment.jsonv2

package chatruntime

import "encoding/json/v2"

// Decode only the ownership fields. Large commands, outputs, deltas and
// message bodies are not materialized as Go strings or maps. This must
// match the exact keys in the original map, not v1 struct case folding.
func decodeToolOwner(data []byte) (kind, id, callID string) {
	var payload struct {
		Item struct {
			Kind   string `json:"kind"`
			ID     string `json:"id"`
			Detail struct {
				CallID string `json:"callId"`
			} `json:"detail"`
		} `json:"item"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return decodeLegacyToolOwner(data)
	}
	return payload.Item.Kind, payload.Item.ID, payload.Item.Detail.CallID
}

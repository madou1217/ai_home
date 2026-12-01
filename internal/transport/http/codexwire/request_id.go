package codexwire

import (
	"encoding/json"
	"strings"
)

// InjectStreamRequestID 为上游流内终态错误帧补充网关 request id。
//
// HTTP 200 头一旦写出就无法再追加响应头，而上游错误帧只带它自己的信息；
// 客户端（Codex TUI）展示流内错误时因此没有任何可回查的 id。这里只在
// type=error / response.failed 的帧上补顶层 aih_request_id，并把 id 追加到
// 可读 message；普通事件逐字节不动。
func InjectStreamRequestID(payload []byte, requestID string) []byte {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" || len(payload) == 0 {
		return payload
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil {
		return payload
	}
	var eventType string
	if json.Unmarshal(object["type"], &eventType) != nil {
		return payload
	}
	if eventType != "error" && eventType != "response.failed" {
		return payload
	}
	if _, exists := object["aih_request_id"]; !exists {
		object["aih_request_id"] = quoteJSON(requestID)
	}
	attachRequestIDSuffix(object, requestID)
	rewritten, err := json.Marshal(object)
	if err != nil {
		return payload
	}
	return rewritten
}

// attachRequestIDSuffix 把 id 追加到错误文案，终端会把 message 原样显示。
func attachRequestIDSuffix(object map[string]json.RawMessage, requestID string) {
	suffix := " (request id: " + requestID + ")"
	if appendMessageSuffix(object, suffix) {
		return
	}
	for _, key := range []string{"error", "detail"} {
		raw, ok := object[key]
		if !ok {
			continue
		}
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) != nil {
			continue
		}
		if appendMessageSuffix(nested, suffix) {
			object[key] = marshalJSON(nested)
			return
		}
	}
	raw, ok := object["response"]
	if !ok {
		return
	}
	var response map[string]json.RawMessage
	if json.Unmarshal(raw, &response) != nil {
		return
	}
	if nestedRaw, ok := response["error"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(nestedRaw, &nested) == nil && appendMessageSuffix(nested, suffix) {
			response["error"] = marshalJSON(nested)
			object["response"] = marshalJSON(response)
			return
		}
	}
	if appendMessageSuffix(response, suffix) {
		object["response"] = marshalJSON(response)
	}
}

func appendMessageSuffix(object map[string]json.RawMessage, suffix string) bool {
	raw, ok := object["message"]
	if !ok {
		return false
	}
	var message string
	if json.Unmarshal(raw, &message) != nil || strings.TrimSpace(message) == "" {
		return false
	}
	if strings.Contains(message, "request id:") {
		return true
	}
	object["message"] = quoteJSON(message + suffix)
	return true
}

func quoteJSON(value string) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("\"\"")
	}
	return encoded
}

func marshalJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return encoded
}

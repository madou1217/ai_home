package chatruntime

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Only adjacent, additive text notifications with a complete wire identity can
// share a callback. Extra parameters may acquire distinct protocol semantics.
type codexDeltaIdentity struct {
	threadID, turnID, itemID string
	index                    int64
}

type codexTextBatch struct {
	identity codexDeltaIdentity
	params   map[string]any
	chunks   []string
}

func codexBatchableText(method string, raw json.RawMessage) *codexTextBatch {
	var indexField string
	switch method {
	case "item/agentMessage/delta", "item/plan/delta",
		"item/commandExecution/outputDelta", "item/fileChange/outputDelta":
	case "item/reasoning/textDelta":
		indexField = "contentIndex"
	case "item/reasoning/summaryTextDelta":
		indexField = "summaryIndex"
	default:
		return nil
	}

	var envelope map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil
	}
	envelopeFields := 2 // method and params
	if version, exists := envelope["jsonrpc"]; exists {
		if version != "2.0" {
			return nil
		}
		envelopeFields++
	}
	// Codex also stamps individual notifications with their emission time.
	// This is transport metadata, not part of the item or its delta. Keep
	// unknown envelope fields (and malformed timestamps) as batch barriers.
	if emitted, exists := envelope["emittedAtMs"]; exists {
		if ms, ok := asSafeInt64(emitted); !ok || ms < 0 {
			return nil
		}
		envelopeFields++
	}
	params, ok := envelope["params"].(map[string]any)
	if len(envelope) != envelopeFields || envelope["method"] != method || !ok {
		return nil
	}
	threadID, _ := params["threadId"].(string)
	turnID, _ := params["turnId"].(string)
	itemID, _ := params["itemId"].(string)
	chunk, ok := params["delta"].(string)
	if !ok || strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" || strings.TrimSpace(itemID) == "" {
		return nil
	}

	fields := 4
	var index int64
	if indexField != "" {
		index, ok = asSafeInt64(params[indexField])
		if !ok || index < 0 {
			return nil
		}
		fields++
	}
	if len(params) != fields {
		return nil
	}
	return &codexTextBatch{
		identity: codexDeltaIdentity{threadID: threadID, turnID: turnID, itemID: itemID, index: index},
		params:   params,
		chunks:   []string{chunk},
	}
}

func (b *codexTextBatch) notificationParams() map[string]any {
	if len(b.chunks) > 1 {
		b.params["delta"] = strings.Join(b.chunks, "")
	}
	return b.params
}
